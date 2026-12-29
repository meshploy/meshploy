package dokploy

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"strings"

	"github.com/meshploy/apps/cli/internal/migrate"
)

// Reading what Dokploy keeps encrypted.
//
// Current Dokploy encrypts environments, private keys and tokens in its
// database, with a key derived from a secret its own container holds. The
// migration runs as root on that server, so it reads the same secret and
// decrypts in memory: nothing decrypted is logged or written to the plan.
//
// A value no key opens stays as it was. Everything that carries one checks for
// that, so ciphertext is never handed to Meshploy as if it were a value.

// encryptedPrefix marks a value Dokploy encrypted.
const encryptedPrefix = "enc:v1:"

// legacyAuthSecret is what Dokploy used on an install that set no secret of
// its own, which is public in its source.
const legacyAuthSecret = "better-auth-secret-123456789"

// restoredKeysFile holds keys that came with a backup restored from another
// server. A var for tests.
var restoredKeysFile = "/etc/dokploy/encryption.key"

func isEncrypted(v string) bool { return strings.HasPrefix(v, encryptedPrefix) }

// hasEncrypted reports whether any line of a block is ciphertext.
func hasEncrypted(block string) bool {
	for _, line := range strings.Split(block, "\n") {
		if isEncrypted(strings.TrimSpace(line)) {
			return true
		}
	}
	return false
}

// readSecretScript prints one of Dokploy's secrets as its server resolves it:
// the variable, or the file its _FILE variable names.
const readSecretScript = `eval "v=\${$1:-}"; eval "f=\${$1_FILE:-}"; if [ -n "$v" ]; then printf %s "$v"; elif [ -n "$f" ]; then cat "$f"; fi`

// encryptionKeys are the keys to try, in Dokploy's order.
func encryptionKeys(r migrate.Runner, docker migrate.Docker, container string) [][]byte {
	secret := func(name string) string {
		if container != "" {
			if out, err := r.Output("docker", "exec", container, "sh", "-c", readSecretScript, "sh", name); err == nil && strings.TrimSpace(out) != "" {
				return strings.TrimSpace(out)
			}
		}
		// The control plane is stopped once the edge is handed over; a secret
		// set as a plain variable is still in its service.
		if svc, ok := docker.Service("dokploy"); ok {
			for _, line := range svc.Env {
				if v, found := strings.CutPrefix(line, name+"="); found {
					return strings.TrimSpace(v)
				}
			}
		}
		return ""
	}
	var keys [][]byte
	for _, s := range []string{secret("ENCRYPTION_KEY"), secret("BETTER_AUTH_SECRET"), legacyAuthSecret} {
		if s == "" {
			continue
		}
		mac := hmac.New(sha256.New, []byte(s))
		mac.Write([]byte("dokploy:db-encryption:v1"))
		keys = append(keys, mac.Sum(nil))
	}
	if b, err := os.ReadFile(filepath.Clean(restoredKeysFile)); err == nil {
		for _, line := range strings.Split(string(b), "\n") {
			if k, err := hex.DecodeString(strings.TrimSpace(line)); err == nil && len(k) == 32 {
				keys = append(keys, k)
			}
		}
	}
	return keys
}

var errNoKey = errors.New("no key on this server opens it")

// decrypt opens one value with the first key that fits.
func decrypt(value string, keys [][]byte) (string, error) {
	raw, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(value, encryptedPrefix))
	const ivLen, tagLen = 12, 16
	if err != nil || len(raw) < ivLen+tagLen {
		return "", errNoKey
	}
	iv, tag, body := raw[:ivLen], raw[ivLen:ivLen+tagLen], raw[ivLen+tagLen:]
	sealed := append(append([]byte(nil), body...), tag...)
	for _, key := range keys {
		block, err := aes.NewCipher(key)
		if err != nil {
			continue
		}
		gcm, err := cipher.NewGCM(block)
		if err != nil {
			continue
		}
		if plain, err := gcm.Open(nil, iv, sealed, nil); err == nil {
			return string(plain), nil
		}
	}
	return "", errNoKey
}

// decryptRows replaces every encrypted column with what it holds. The keys are
// read only when something is encrypted, so an older Dokploy is never asked.
func decryptRows(rows map[string][]Row, keys func() [][]byte) {
	var opened [][]byte
	loaded := false
	for _, table := range rows {
		for _, row := range table {
			for column, v := range row {
				s, ok := v.(string)
				if !ok || !isEncrypted(s) {
					continue
				}
				if !loaded {
					opened, loaded = keys(), true
				}
				if plain, err := decrypt(s, opened); err == nil {
					row[column] = plain
				}
			}
		}
	}
}
