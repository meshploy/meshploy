package service

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"log"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"
	db "github.com/meshploy/packages/db"
	appk8s "github.com/meshploy/packages/server/k8s"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// Errors a password change is refused with before anything has changed.
var (
	ErrNotADatabase       = errors.New("only a database has a password to change")
	ErrDatabaseNotRunning = errors.New("start the database first: its password is kept with its data, and only a running database can change it")
	ErrDatabaseBusy       = errors.New("this database is being deployed: change its password once that has finished")
	ErrSamePassword       = errors.New("that is its password already")
	ErrPasswordFormat     = errors.New("a database password is 12 to 128 letters, digits and - _ . ~ and starts with a letter or digit, so that it works inside a connection URL")
)

// databasePasswordFormat keeps a chosen password to what a URL, a shell and an
// .env file all take as it is: apps carry it inside their connection URLs,
// where anything else would have to be encoded differently in each.
var databasePasswordFormat = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._~-]{11,127}$`)

// PasswordHolder is something that connects with a database's password, or a
// place the password is written.
type PasswordHolder struct {
	ID    uuid.UUID `json:"-"`
	Kind  string    `json:"kind" enum:"service,job,variable_group,config_file,stack"`
	Name  string    `json:"name"`
	Level string    `json:"level" doc:"The environment level it is in; production for a project's own"`
	Note  string    `json:"note,omitempty" doc:"Why it is left to a person"`
}

// PasswordUses is who a database's new password reaches, and who it does not.
type PasswordUses struct {
	// Updated get the new password: services are redeployed, jobs take it at
	// their next run.
	Updated []PasswordHolder `json:"updated"`
	// ByHand hold the password where Meshploy cannot change it.
	ByHand []PasswordHolder `json:"by_hand"`
}

// MayEdit says whether whoever changes a password may edit something else that
// holds it: a kind of PasswordHolder, its ID and its project. The right to
// change one database is not the right to write in every app beside it, and a
// chosen password would otherwise replace any text of theirs. Nil allows all.
type MayEdit func(kind string, id, projectID uuid.UUID) bool

// changesPasswordInside says whether an engine keeps its password with its
// data, where only a statement changes it. The others take it from what they
// are started with.
func changesPasswordInside(e db.DatabaseEngine) bool {
	return e == db.DatabasePostgres || e == db.DatabaseMySQL || e == db.DatabaseMongoDB
}

// passwordChangeScript is the shell script that changes the password inside a
// running database, or empty for an engine that takes it at start. It is fed
// to the shell on stdin: a command line is kept in the cluster's audit log.
// next must match databasePasswordFormat.
func passwordChangeScript(engine db.DatabaseEngine, user, name, old, next string) string {
	switch engine {
	case db.DatabasePostgres:
		// The statement carries the password, so it is kept out of the
		// server's own log.
		return fmt.Sprintf(`export PGPASSWORD='%s'
psql -q -v ON_ERROR_STOP=1 -U '%s' -d '%s' <<'MESHPLOY_SQL'
SET log_statement = 'none';
SET log_min_duration_statement = -1;
SET log_min_error_statement = 'panic';
ALTER ROLE "%s" WITH PASSWORD '%s';
MESHPLOY_SQL
`, shellEsc(old), shellEsc(user), shellEsc(name), strings.ReplaceAll(user, `"`, `""`), next)

	case db.DatabaseMySQL:
		// Meshploy gives root the same password, so root's goes with it. A
		// database brought from elsewhere may have a root of its own, and then
		// the user changes theirs alone.
		q := strings.ReplaceAll(strings.ReplaceAll(user, `\`, `\\`), "'", `\'`)
		return fmt.Sprintf(`export MYSQL_PWD='%s'
if mysql -u root -e 'SELECT 1' >/dev/null 2>&1; then
mysql -u root <<'MESHPLOY_SQL'
ALTER USER IF EXISTS 'root'@'localhost' IDENTIFIED BY '%[2]s', 'root'@'%%' IDENTIFIED BY '%[2]s', '%[3]s'@'%%' IDENTIFIED BY '%[2]s';
MESHPLOY_SQL
else
mysql -u '%[4]s' <<'MESHPLOY_SQL'
ALTER USER USER() IDENTIFIED BY '%[2]s';
MESHPLOY_SQL
fi
`, shellEsc(old), next, q, shellEsc(user))

	case db.DatabaseMongoDB:
		js := fmt.Sprintf(`db.getSiblingDB("admin").changeUserPassword(%q, %q)`, user, next)
		return fmt.Sprintf(`m=mongosh; command -v mongosh >/dev/null 2>&1 || m=mongo
"$m" --quiet -u '%s' -p '%s' --authenticationDatabase admin admin --eval '%s'
`, shellEsc(user), shellEsc(old), shellEsc(js))
	}
	return ""
}

// passwordCheckScript signs in with a password the way an app does, over the
// network: the Postgres image lets anyone in from inside its own container.
func passwordCheckScript(engine db.DatabaseEngine, user, name, pass string) string {
	u, n, p := shellEsc(user), shellEsc(name), shellEsc(pass)
	switch engine {
	case db.DatabasePostgres:
		return fmt.Sprintf("PGCONNECT_TIMEOUT=5 PGPASSWORD='%s' psql -h \"$(hostname -i | cut -d' ' -f1)\" -U '%s' -d '%s' -c 'SELECT 1'\n", p, u, n)
	case db.DatabaseMySQL:
		return fmt.Sprintf("MYSQL_PWD='%s' mysql --connect-timeout=5 -h 127.0.0.1 -u '%s' -e 'SELECT 1'\n", p, u)
	case db.DatabaseMongoDB:
		return fmt.Sprintf(`m=mongosh; command -v mongosh >/dev/null 2>&1 || m=mongo
"$m" --quiet -u '%s' -p '%s' --authenticationDatabase admin admin --eval 'db.runCommand({ping: 1})'
`, u, p)
	case db.DatabaseClickHouse:
		return fmt.Sprintf("clickhouse-client -u '%s' --password '%s' -q 'SELECT 1'\n", u, p)
	default: // redis, dragonfly
		return redisAuth(pass) + "[ \"$(redis-cli ping)\" = PONG ]\n"
	}
}

// ─── Finding and replacing the password ───────────────────────────────────────

// passwordSwap replaces a database's old password with its new one in text
// that carries it: an app's variables, a stack's, a config file.
type passwordSwap struct {
	forms []string // the old password, as it is and as URLs encode it
	next  string
	hosts []string // the names the database is reached by
	// distinct says the old password is long enough, and no other database's,
	// to be replaced wherever it stands. One that is not ("postgres") is
	// replaced only in a URL that names this database.
	distinct bool
}

const distinctPasswordLen = 12

func newPasswordSwap(old, next string, hosts []string, shared bool) passwordSwap {
	w := passwordSwap{next: next, distinct: len(old) >= distinctPasswordLen && !shared}
	seen := map[string]bool{"": true}
	for _, f := range []string{old, url.QueryEscape(old), url.PathEscape(old), strings.TrimPrefix(url.UserPassword("", old).String(), ":")} {
		if !seen[f] {
			seen[f] = true
			w.forms = append(w.forms, f)
		}
	}
	for _, h := range hosts {
		if h != "" {
			w.hosts = append(w.hosts, regexp.QuoteMeta(h))
		}
	}
	return w
}

func isWordByte(b byte) bool {
	return b >= '0' && b <= '9' || b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z'
}

// replaceWhole replaces old where it is not part of a longer word.
func replaceWhole(text, old, next string) string {
	var out strings.Builder
	for from := 0; ; {
		i := strings.Index(text[from:], old)
		if i < 0 {
			out.WriteString(text[from:])
			return out.String()
		}
		i += from
		end := i + len(old)
		if i > 0 && isWordByte(text[i-1]) || end < len(text) && isWordByte(text[end]) {
			out.WriteString(text[from : i+1])
			from = i + 1
			continue
		}
		out.WriteString(text[from:i])
		out.WriteString(next)
		from = end
	}
}

// apply is text with the new password in the old one's place.
func (w passwordSwap) apply(text string) string {
	if text == "" {
		return text
	}
	for _, f := range w.forms {
		if !strings.Contains(text, f) {
			continue
		}
		if len(w.hosts) > 0 {
			inURL := regexp.MustCompile(":" + regexp.QuoteMeta(f) + "@((?:" + strings.Join(w.hosts, "|") + ")(?:[^A-Za-z0-9-]|$))")
			text = inURL.ReplaceAllString(text, ":"+strings.ReplaceAll(w.next, "$", "$$")+"@$1")
		}
		if w.distinct {
			text = replaceWhole(text, f, w.next)
		}
	}
	return text
}

var passwordKey = regexp.MustCompile(`(?i)pass|pwd|secret|url|uri|dsn|conn`)

// left says whether a variable still holds a password too common to replace
// without a person looking: "postgres" may be this database's, or a name.
func (w passwordSwap) left(key, value string) bool {
	if w.distinct || !passwordKey.MatchString(key) {
		return false
	}
	value = strings.Trim(value, `"'`)
	for _, f := range w.forms {
		if value == f || strings.Contains(value, ":"+f+"@") {
			return true
		}
	}
	return false
}

// envBlock is apply over an .env block's values; its keys are left alone.
func (w passwordSwap) envBlock(block string) (out string, left bool) {
	lines := strings.Split(block, "\n")
	for i, line := range lines {
		key, value, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		v := w.apply(value)
		lines[i] = key + "=" + v
		left = left || w.left(key, strings.TrimSpace(v))
	}
	return strings.Join(lines, "\n"), left
}

func (w passwordSwap) list(in db.StringArray) (db.StringArray, bool) {
	out, changed := make(db.StringArray, len(in)), false
	for i, v := range in {
		out[i] = w.apply(v)
		changed = changed || out[i] != v
	}
	return out, changed
}

// passwordScope is the project levels a database's password can be written in:
// its own, those below it, which borrow from it, and their previews. A level
// above uses nothing from below, so it is not looked at.
func passwordScope(ctx context.Context, tx *gorm.DB, project db.Project) (ids []uuid.UUID, levels map[uuid.UUID]string, err error) {
	root := project.ID
	if project.ParentProjectID != nil {
		root = *project.ParentProjectID
	}
	var chain []db.Project
	if err := tx.WithContext(ctx).Where("id = ? OR parent_project_id = ?", root, root).Find(&chain).Error; err != nil {
		return nil, nil, err
	}
	levelOf := map[uuid.UUID]int{}
	for _, p := range chain {
		levelOf[p.ID] = p.EnvLevel
	}
	levels = map[uuid.UUID]string{}
	for _, p := range chain {
		level := p.EnvLevel
		if p.PreviewOf != nil {
			level = levelOf[*p.PreviewOf] // it may use what the level it copies uses
		}
		sibling := project.PreviewOf != nil && p.ID != project.ID // nothing uses a preview's
		if sibling || level < project.EnvLevel {
			continue
		}
		ids = append(ids, p.ID)
		levels[p.ID] = p.EnvName
		if p.ParentProjectID == nil {
			levels[p.ID] = "production"
		}
	}
	return ids, levels, nil
}

// swapPassword writes the new password wherever the old one is written in the
// database's scope, and says where that was. With write false nothing is
// saved: it is what the console shows before anyone confirms.
func (s *DeploymentService) swapPassword(ctx context.Context, tx *gorm.DB, svc db.Service, dc db.DatabaseConfig, next string, write bool, may MayEdit) (PasswordUses, error) {
	uses := PasswordUses{Updated: []PasswordHolder{}, ByHand: []PasswordHolder{}}
	old := string(dc.DBPassword)
	if old == "" {
		return uses, nil
	}
	ids, levels, err := passwordScope(ctx, tx, svc.Project)
	if err != nil {
		return uses, err
	}
	// Two databases given one password by a stack: whose a copy of it is
	// cannot be told, except in a URL.
	var others []db.DatabaseConfig
	if err := tx.WithContext(ctx).Where("service_id <> ? AND service_id IN (?)", svc.ID,
		tx.Model(&db.Service{}).Select("id").Where("project_id IN ?", ids)).Find(&others).Error; err != nil {
		return uses, err
	}
	shared := old == dc.DBUser || old == dc.DBName
	for _, o := range others {
		shared = shared || string(o.DBPassword) == old
	}
	swap := newPasswordSwap(old, next, []string{databaseWorkloadName(&svc, &dc), slugify(svc.Name), svc.Name}, shared)

	updated := func(h PasswordHolder) { uses.Updated = append(uses.Updated, h) }
	byHand := func(h PasswordHolder, note string) { h.Note = note; uses.ByHand = append(uses.ByHand, h) }
	const notYours = "it holds this password, and you may not edit it: ask someone who may"
	barred := func(h PasswordHolder, project uuid.UUID, holds bool) bool {
		if !holds || may == nil || may(h.Kind, h.ID, project) {
			return false
		}
		byHand(h, notYours)
		return true
	}
	const common = "it may hold this password, which is too common, or shared with another database, to replace on its own"
	save := func(model any, id uuid.UUID, fields map[string]any) error {
		if !write || len(fields) == 0 {
			return nil
		}
		return tx.WithContext(ctx).Model(model).Where("id = ?", id).Updates(fields).Error
	}
	locked := func() *gorm.DB {
		q := tx.WithContext(ctx)
		if write {
			q = q.Clauses(clause.Locking{Strength: "UPDATE"})
		}
		return q
	}

	var services []db.Service
	if err := locked().Where("project_id IN ?", ids).Order("name").Find(&services).Error; err != nil {
		return uses, err
	}
	names := map[uuid.UUID]db.Service{}
	for _, c := range services {
		names[c.ID] = c
		h := PasswordHolder{ID: c.ID, Kind: "service", Name: c.Name, Level: levels[c.ProjectID]}
		fields := map[string]any{}
		env, left := swap.envBlock(string(c.EnvVars))
		if env != string(c.EnvVars) {
			fields["env_vars"] = db.EncryptedString(env)
		}
		if v := swap.apply(c.HealthcheckCmd); v != c.HealthcheckCmd {
			fields["healthcheck_cmd"] = v
		}
		if v := swap.apply(c.StartCommand); v != c.StartCommand {
			fields["start_command"] = v
		}
		if v, changed := swap.list(c.Command); changed {
			fields["command"] = v
		}
		if v, changed := swap.list(c.Args); changed {
			fields["args"] = v
		}
		if c.ID != svc.ID && barred(h, c.ProjectID, len(fields) > 0) {
			continue
		}
		if err := save(&db.Service{}, c.ID, fields); err != nil {
			return uses, err
		}
		if c.ID == svc.ID {
			continue
		}
		if len(fields) > 0 {
			updated(h)
		}
		if left {
			byHand(h, common)
		}
	}

	var builds []db.BuildConfig
	if err := locked().Where("service_id IN (?)", tx.Model(&db.Service{}).Select("id").Where("project_id IN ?", ids)).Find(&builds).Error; err != nil {
		return uses, err
	}
	for _, b := range builds {
		fields := map[string]any{}
		if env, _ := swap.envBlock(string(b.BuildEnvVars)); env != string(b.BuildEnvVars) {
			fields["build_env_vars"] = db.EncryptedString(env)
		}
		args, changed := db.EnvVarsMap{}, false
		for k, v := range b.BuildArgs {
			args[k] = swap.apply(v)
			changed = changed || args[k] != v
		}
		if changed {
			fields["build_args"] = args
		}
		if len(fields) == 0 {
			continue
		}
		c := names[b.ServiceID]
		h := PasswordHolder{ID: c.ID, Kind: "service", Name: c.Name, Level: levels[c.ProjectID]}
		if barred(h, c.ProjectID, true) {
			continue
		}
		if err := save(&db.BuildConfig{}, b.ID, fields); err != nil {
			return uses, err
		}
		byHand(h,
			"its build variables get the new password, but the image it runs was built with the old one: build it again")
	}

	var jobs []db.Job
	if err := locked().Where("project_id IN ?", ids).Order("name").Find(&jobs).Error; err != nil {
		return uses, err
	}
	for _, j := range jobs {
		h := PasswordHolder{ID: j.ID, Kind: "job", Name: j.Name, Level: levels[j.ProjectID]}
		fields := map[string]any{}
		env, left := swap.envBlock(string(j.EnvVars))
		if env != string(j.EnvVars) {
			fields["env_vars"] = db.EncryptedString(env)
		}
		if v := swap.apply(j.Command); v != j.Command {
			fields["command"] = v
		}
		if barred(h, j.ProjectID, len(fields) > 0) {
			continue
		}
		if err := save(&db.Job{}, j.ID, fields); err != nil {
			return uses, err
		}
		if len(fields) > 0 {
			updated(h)
		}
		if left {
			byHand(h, common)
		}
	}

	var groups []db.VariableGroup
	if err := tx.WithContext(ctx).Preload("Items").Where("project_id IN ? AND system_managed = ?", ids, false).Order("name").Find(&groups).Error; err != nil {
		return uses, err
	}
	for _, g := range groups {
		h := PasswordHolder{ID: g.ID, Kind: "variable_group", Name: g.Name, Level: levels[g.ProjectID]}
		values, left := map[uuid.UUID]string{}, false
		for _, it := range g.Items {
			v := swap.apply(string(it.Value))
			left = left || swap.left(it.Key, v)
			if v != string(it.Value) {
				values[it.ID] = v
			}
		}
		if barred(h, g.ProjectID, len(values) > 0) {
			continue
		}
		for id, v := range values {
			if err := save(&db.VariableGroupItem{}, id, map[string]any{"value": db.EncryptedString(v)}); err != nil {
				return uses, err
			}
		}
		if len(values) > 0 {
			updated(h)
		}
		if left {
			byHand(h, common)
		}
	}

	var files []db.ConfigFile
	if err := locked().Where("project_id IN ?", ids).Order("name").Find(&files).Error; err != nil {
		return uses, err
	}
	for _, f := range files {
		v := swap.apply(string(f.Content))
		if v == string(f.Content) {
			continue
		}
		h := PasswordHolder{ID: f.ID, Kind: "config_file", Name: f.Name, Level: levels[f.ProjectID]}
		if barred(h, f.ProjectID, true) {
			continue
		}
		if err := save(&db.ConfigFile{}, f.ID, map[string]any{"content": db.EncryptedString(v)}); err != nil {
			return uses, err
		}
		updated(h)
	}

	// A stack's next apply writes its services' variables again from here.
	var stacks []db.Stack
	if err := locked().Where("project_id IN ?", ids).Order("name").Find(&stacks).Error; err != nil {
		return uses, err
	}
	for _, st := range stacks {
		h := PasswordHolder{ID: st.ID, Kind: "stack", Name: st.Name, Level: levels[st.ProjectID]}
		fields, left := map[string]any{}, false
		vars, changed := db.JSONObject{}, false
		for k, raw := range st.Variables {
			vars[k] = raw
			if text, ok := raw.(string); ok {
				v := swap.apply(text)
				vars[k] = v
				changed = changed || v != text
				left = left || swap.left(k, v)
			}
		}
		if changed {
			fields["variables"] = vars
		}
		inFile := swap.apply(st.Spec) != st.Spec
		if inFile && st.GitMode == db.StackGitModeRaw {
			fields["spec"] = swap.apply(st.Spec)
		}
		if barred(h, st.ProjectID, len(fields) > 0) {
			continue
		}
		if err := save(&db.Stack{}, st.ID, fields); err != nil {
			return uses, err
		}
		if len(fields) > 0 {
			updated(h)
		}
		if inFile && st.GitMode != db.StackGitModeRaw {
			byHand(h, "the password is written in its file in Git, and its next sync brings the old one back: change it there")
		} else if left {
			byHand(h, common)
		}
	}
	return uses, nil
}

// readers are the services and jobs that read the database's published
// variables, or have password written in what they run with: who has to start
// again to use it.
func (s *DeploymentService) readers(ctx context.Context, tx *gorm.DB, svc db.Service, dc db.DatabaseConfig, may MayEdit) ([]PasswordHolder, error) {
	deps, err := s.varGroups.Dependents(ctx, svc.ID)
	if err != nil {
		return nil, err
	}
	var out []PasswordHolder
	seen := map[uuid.UUID]bool{svc.ID: true}
	add := func(h PasswordHolder) {
		if !seen[h.ID] {
			seen[h.ID] = true
			out = append(out, h)
		}
	}
	for _, d := range deps {
		add(PasswordHolder{ID: d.ID, Kind: d.Kind, Name: d.Name, Level: d.Level})
	}
	uses, err := s.swapPassword(ctx, tx, svc, dc, "-", false, may)
	if err != nil {
		return nil, err
	}
	_, levels, err := passwordScope(ctx, tx, svc.Project)
	if err != nil {
		return nil, err
	}
	var services []db.Service
	var jobs []db.Job
	for _, h := range uses.Updated {
		switch h.Kind {
		case "service", "job":
			add(h)
		case "variable_group":
			if err := tx.WithContext(ctx).Where("id IN (?)", tx.Model(&db.ServiceVariableGroup{}).Select("service_id").Where("group_id = ?", h.ID)).Find(&services).Error; err != nil {
				return nil, err
			}
			if err := tx.WithContext(ctx).Where("id IN (?)", tx.Model(&db.JobVariableGroup{}).Select("job_id").Where("group_id = ?", h.ID)).Find(&jobs).Error; err != nil {
				return nil, err
			}
			for _, j := range jobs {
				add(PasswordHolder{ID: j.ID, Kind: "job", Name: j.Name, Level: levels[j.ProjectID]})
			}
		case "config_file":
			if err := tx.WithContext(ctx).Where("id IN (?)", tx.Model(&db.ServiceConfigFile{}).Select("service_id").Where("config_file_id = ?", h.ID)).Find(&services).Error; err != nil {
				return nil, err
			}
		}
		for _, c := range services {
			add(PasswordHolder{ID: c.ID, Kind: "service", Name: c.Name, Level: levels[c.ProjectID]})
		}
		services, jobs = nil, nil
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Kind > out[j].Kind }) // services, then jobs
	return out, nil
}

// PasswordUses is who a new password for the database would reach.
func (s *DeploymentService) PasswordUses(ctx context.Context, serviceID uuid.UUID, may MayEdit) (*PasswordUses, error) {
	svc, dc, err := s.loadDatabase(ctx, s.db, serviceID)
	if err != nil {
		return nil, err
	}
	return s.passwordUses(ctx, s.db, *svc, *dc, may)
}

func (s *DeploymentService) passwordUses(ctx context.Context, tx *gorm.DB, svc db.Service, dc db.DatabaseConfig, may MayEdit) (*PasswordUses, error) {
	uses, err := s.swapPassword(ctx, tx, svc, dc, "-", false, may)
	if err != nil {
		return nil, err
	}
	who, err := s.readers(ctx, tx, svc, dc, may)
	if err != nil {
		return nil, err
	}
	if who == nil {
		who = []PasswordHolder{}
	}
	uses.Updated = who
	return &uses, nil
}

func (s *DeploymentService) loadDatabase(ctx context.Context, tx *gorm.DB, serviceID uuid.UUID) (*db.Service, *db.DatabaseConfig, error) {
	var svc db.Service
	if err := tx.WithContext(ctx).Preload("Project").Preload("Ports").First(&svc, "id = ?", serviceID).Error; err != nil {
		return nil, nil, err
	}
	if svc.Type != db.ServiceTypeDatabase {
		return nil, nil, ErrNotADatabase
	}
	var dc db.DatabaseConfig
	if err := tx.WithContext(ctx).Where("service_id = ?", serviceID).First(&dc).Error; err != nil {
		return nil, nil, err
	}
	return &svc, &dc, nil
}

// ─── Changing it ──────────────────────────────────────────────────────────────

// DatabasePasswordChange is a password change under way.
type DatabasePasswordChange struct {
	// Deployment follows the restart of the database and its apps. Nil when
	// the database is stopped: it takes the password when it starts.
	Deployment *db.Deployment `json:"deployment,omitempty"`
	Uses       PasswordUses   `json:"uses"`
}

// ChangeDatabasePassword gives a database a new password (generated when next
// is empty) and everything of its project that connects with the old one.
//
// The password is changed inside the database and saved together, or not at
// all. Then the database restarts, which ends the connections opened with the
// old password, and once it answers to the new one, what connects to it is
// started again.
func (s *DeploymentService) ChangeDatabasePassword(ctx context.Context, serviceID uuid.UUID, next string, may MayEdit) (*DatabasePasswordChange, error) {
	if next == "" {
		b := make([]byte, 16)
		if _, err := rand.Read(b); err != nil {
			return nil, err
		}
		next = hex.EncodeToString(b)
	}
	if !databasePasswordFormat.MatchString(next) {
		return nil, ErrPasswordFormat
	}
	if s.k8s == nil {
		return nil, ErrK8sNotConfigured
	}

	change := &DatabasePasswordChange{}
	var svc *db.Service
	var dc *db.DatabaseConfig
	changedInside := false
	namespace, container := "", ""
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		// Two changes at once would leave the database with one password and
		// its apps with the other: the row is the lock.
		var row db.Service
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Select("id").First(&row, "id = ?", serviceID).Error; err != nil {
			return err
		}
		var err error
		if svc, dc, err = s.loadDatabase(ctx, tx, serviceID); err != nil {
			return err
		}
		if err := checkProjectHold(ctx, tx, svc.ProjectID); err != nil {
			return err
		}
		old := string(dc.DBPassword)
		if old == next {
			return ErrSamePassword
		}
		var busy int64
		if err := tx.Model(&db.Deployment{}).Where("service_id = ? AND status IN ?", serviceID,
			[]db.DeploymentStatus{db.DeploymentPending, db.DeploymentBuilding, db.DeploymentDeploying}).Count(&busy).Error; err != nil {
			return err
		}
		if busy > 0 {
			return ErrDatabaseBusy
		}
		running := svc.Status == db.ServiceRunning
		if !running && changesPasswordInside(dc.Engine) {
			return ErrDatabaseNotRunning
		}
		uses, err := s.passwordUses(ctx, tx, *svc, *dc, may)
		if err != nil {
			return err
		}
		change.Uses = *uses
		if _, err := s.swapPassword(ctx, tx, *svc, *dc, next, true, may); err != nil {
			return err
		}
		if err := tx.Model(&db.DatabaseConfig{}).Where("id = ?", dc.ID).Update("db_password", db.EncryptedString(next)).Error; err != nil {
			return err
		}
		if running {
			change.Deployment = &db.Deployment{ServiceID: svc.ID, Status: db.DeploymentDeploying, Image: svc.Image,
				Source: db.DeploySourcePassword, Log: "Changing the password…\n"}
			if err := tx.Create(change.Deployment).Error; err != nil {
				return err
			}
		}
		// Last, so a failure above leaves the database as it was.
		namespace, container = svc.Project.Slug, databaseWorkloadName(svc, dc)
		if script := passwordChangeScript(dc.Engine, dc.DBUser, dc.DBName, old, next); script != "" {
			if err := s.runInDatabase(ctx, namespace, container, script); err != nil {
				// The answer can be lost after the change was made: only the
				// database knows.
				if s.runInDatabase(ctx, namespace, container, passwordCheckScript(dc.Engine, dc.DBUser, dc.DBName, next)) != nil {
					return fmt.Errorf("the database refused the change, and nothing was changed: %s", hidePasswords(err.Error(), old, next))
				}
			}
			changedInside = true
		}
		return nil
	})
	if err != nil {
		if changedInside {
			// Not saved, so everything still has the old one: so must the database.
			back, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Minute)
			defer cancel()
			if undo := s.runInDatabase(back, namespace, container, passwordChangeScript(dc.Engine, dc.DBUser, dc.DBName, next, string(dc.DBPassword))); undo != nil {
				log.Printf("database %s: its password was changed but not saved, and putting it back failed: %s", svc.Name, hidePasswords(undo.Error(), next, string(dc.DBPassword)))
			}
		}
		return nil, err
	}

	if change.Deployment == nil {
		if err := s.varGroups.UpsertSystemGroup(ctx, svc, svc.Project.Slug); err != nil {
			log.Printf("database %s: publish its new password: %v", svc.Name, err)
		}
		return change, nil
	}
	dep := *change.Deployment
	go s.followPasswordChange(context.WithoutCancel(ctx), dep)
	return change, nil
}

// passwordAnswerTimeout is how long a restarted database has to accept its new
// password: a large one replays its log first.
var passwordAnswerTimeout = 5 * time.Minute

// followPasswordChange restarts a database whose saved password has changed,
// and then what connects to it. Everything it does is read from what is saved,
// so an API that restarted meanwhile does it again.
func (s *DeploymentService) followPasswordChange(ctx context.Context, dep db.Deployment) {
	// Asked for before an upgrade of k3s, and picked up during it by an API
	// that restarted: what is applied meanwhile could be taken back.
	s.k3s.Wait(ctx)
	text := dep.Log
	say := func(line string) { s.appendLog(dep.ID, &text, line) }

	svc, dc, err := s.loadDatabase(ctx, s.db, dep.ServiceID)
	if err != nil {
		s.failDeployment(dep.ID, text+"The database could not be read: "+err.Error())
		return
	}
	container := databaseWorkloadName(svc, dc)
	say("The new password is saved. Restarting the database, which closes the connections opened with the old one…")
	if err := s.applyDatabaseWorkload(ctx, svc, dc, nil); err != nil {
		s.failDeployment(dep.ID, text+"The password was changed, but the database could not be restarted: "+err.Error()+"\nDeploy it again, and then what connects to it.")
		return
	}
	answers := false
	res := appk8s.WatchRollout(ctx, s.k8s, container, svc.Project.Slug, rolloutTimeout, say)
	if res.Succeeded {
		check := passwordCheckScript(dc.Engine, dc.DBUser, dc.DBName, string(dc.DBPassword))
		for deadline := time.Now().Add(passwordAnswerTimeout); ; time.Sleep(2 * time.Second) {
			if err = s.runInDatabase(ctx, svc.Project.Slug, container, check); err == nil {
				answers = true
				say("The database accepts the new password.")
				break
			}
			if time.Now().After(deadline) {
				res.Reason = "it does not accept the new password: " + hidePasswords(err.Error(), string(dc.DBPassword))
				break
			}
		}
	}

	// Started again even when the database is not back: with the old password
	// they could never connect, whenever it returns.
	who, err := s.readers(ctx, s.db, *svc, *dc, nil)
	if err != nil {
		say("warning: what connects to it could not be read, so nothing was redeployed: " + err.Error())
	}
	for _, h := range who {
		if note := s.takeNewPassword(ctx, h); note != "" {
			say(note)
		}
	}
	if !answers {
		s.failDeployment(dep.ID, text+"\nThe password was changed, but the database did not come back: "+res.Reason)
		return
	}
	s.markDeployed(ctx, svc, svc.Image)
	s.succeedDeployment(ctx, dep.ID, svc.ID, text+"Password changed.\n", "")
}

// takeNewPassword starts a service or a job's schedule again with the
// variables it has now, and returns what to say about it.
func (s *DeploymentService) takeNewPassword(ctx context.Context, h PasswordHolder) string {
	name := h.Name + " (" + h.Level + ")"
	if h.Kind == "job" {
		if s.jobs == nil {
			return ""
		}
		if err := s.jobs.ReapplySchedule(ctx, h.ID); err != nil {
			return "warning: the schedule of " + name + ": " + err.Error()
		}
		return "The job " + name + " uses it from its next run."
	}
	var c db.Service
	if err := s.db.WithContext(ctx).First(&c, "id = ?", h.ID).Error; err != nil {
		return "warning: " + name + ": " + err.Error()
	}
	if c.RunOnce || c.Status == db.ServiceStopped {
		return name + " is not running, and uses it when it next starts."
	}
	_, err := s.Redeploy(ctx, h.ID)
	if errors.Is(err, ErrNothingToRedeploy) {
		err = s.ReapplyService(ctx, h.ID) // started without ever being deployed
	}
	if err != nil {
		return "warning: " + name + " still has the old password, redeploy it: " + err.Error()
	}
	return "Redeploying " + name + "."
}

// runInDatabase runs a shell script in the database's container.
func (s *DeploymentService) runInDatabase(ctx context.Context, namespace, container, script string) error {
	if s.execInDatabase != nil {
		return s.execInDatabase(ctx, namespace, container, script)
	}
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	pod, err := appk8s.FindRunningPod(ctx, s.k8s, namespace, container)
	if err != nil {
		return err
	}
	return appk8s.ExecRestoreCommand(ctx, s.k8s, s.cluster.RestConfig(), namespace, pod, container, []string{"sh", "-s"}, strings.NewReader(script))
}

// hidePasswords takes passwords out of what a database said about them.
func hidePasswords(text string, passwords ...string) string {
	for _, p := range passwords {
		if p != "" {
			text = strings.ReplaceAll(text, p, "••••")
		}
	}
	return text
}
