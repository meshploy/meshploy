package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

// manifestName is written last: files without it are not a finished download.
const manifestName = ".meshploy-manifest.json"

// Spec is what to download. The API writes it.
type Spec struct {
	Dir string `json:"dir"`
	// MaxBytes is the most all the files may take together.
	MaxBytes int64  `json:"max_bytes"`
	Files    []File `json:"files"`
	// Recheck hashes files already here instead of trusting the manifest.
	Recheck bool `json:"recheck,omitempty"`
}

// File is one file: Size and SHA256 are empty until they are known.
type File struct {
	Path   string `json:"path"`
	URL    string `json:"url,omitempty"`
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256"`
}

type fetcher struct {
	spec   Spec
	token  string
	client *http.Client
	space  func(dir string) (free, total int64, err error)
	say    func(kind, text string)

	done, total int64
	lastSaid    time.Time
}

// fetch downloads what is not here yet and returns every file as it is.
func (f *fetcher) fetch(ctx context.Context) ([]File, error) {
	if len(f.spec.Files) == 0 {
		return nil, errors.New("there are no files to download")
	}
	for _, w := range f.spec.Files {
		if !safePath(w.Path) {
			return nil, fmt.Errorf("%q is not a path inside the model", w.Path)
		}
		if u, err := url.Parse(w.URL); err != nil || u.Scheme != "https" || u.Host == "" {
			return nil, fmt.Errorf("%s: its address must start with https://", w.Path)
		}
	}
	if have, ok := f.finished(); ok {
		return have, nil
	}

	var missing int64
	for _, w := range f.spec.Files {
		f.total += w.Size
		missing += w.Size - sizeOf(f.at(w.Path)) - sizeOf(f.partial(w.Path))
	}
	if err := f.room(missing); err != nil {
		return nil, err
	}

	out := make([]File, len(f.spec.Files))
	var taken int64
	for i, w := range f.spec.Files {
		got, err := f.file(ctx, w, f.spec.MaxBytes-taken)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", w.Path, err)
		}
		taken += got.Size
		out[i] = got
	}
	return out, f.finish(out)
}

func (f *fetcher) at(path string) string      { return filepath.Join(f.spec.Dir, filepath.FromSlash(path)) }
func (f *fetcher) partial(path string) string { return f.at(path) + ".partial" }

// finished reports the files a finished download left, when they are the ones
// asked for.
func (f *fetcher) finished() ([]File, bool) {
	b, err := os.ReadFile(f.at(manifestName))
	if err != nil {
		return nil, false
	}
	var have []File
	if json.Unmarshal(b, &have) != nil || len(have) != len(f.spec.Files) {
		return nil, false
	}
	for i, w := range f.spec.Files {
		if have[i].Path != w.Path || (w.SHA256 != "" && have[i].SHA256 != w.SHA256) || sizeOf(f.at(w.Path)) != have[i].Size {
			return nil, false
		}
		if f.spec.Recheck {
			if sum, err := hashFile(f.at(w.Path)); err != nil || sum != have[i].SHA256 {
				f.say("warning", w.Path+" is not the file that was downloaded: it is downloaded again")
				_ = os.Remove(f.at(w.Path))
				_ = os.Remove(f.at(manifestName))
				return nil, false
			}
		}
	}
	return have, true
}

func (f *fetcher) finish(files []File) error {
	b, err := json.Marshal(files)
	if err != nil {
		return err
	}
	tmp := f.at(manifestName) + ".partial"
	if err := os.WriteFile(tmp, b, 0o444); err != nil {
		return err
	}
	return os.Rename(tmp, f.at(manifestName))
}

// room refuses a download that would leave the disk with less than a tenth of
// it free, and warns of one that takes it past four fifths, where the node
// starts removing images to make space.
func (f *fetcher) room(need int64) error {
	free, total, err := f.space(f.spec.Dir)
	if err != nil {
		return fmt.Errorf("read the machine's disk: %w", err)
	}
	left := free - max(need, 0)
	if left < total/10 {
		return errRefused{fmt.Sprintf("the machine has %s free of %s, and this needs %s more. A tenth of the disk is kept free", size(free), size(total), size(max(need, 0)))}
	}
	if left < total/5 {
		f.say("warning", fmt.Sprintf("the machine's disk will be more than 80%% full, with %s left of %s", size(left), size(total)))
	}
	return nil
}

// roomEvery is how much is written between two looks at the disk.
var roomEvery = int64(256 << 20)

// stillRoom refuses to go on once the disk's last tenth is reached: another
// download, or anything else, may be filling it meanwhile.
func (f *fetcher) stillRoom() error {
	free, total, err := f.space(f.spec.Dir)
	if err != nil {
		return fmt.Errorf("read the machine's disk: %w", err)
	}
	if free < total/10 {
		return errRefused{fmt.Sprintf("the machine's disk filled up meanwhile, with %s free of %s. A tenth of it is kept free", size(free), size(total))}
	}
	return nil
}

// attempts is how many times a file is asked for before giving up.
const attempts = 5

// backoff is the pause after a failed attempt, longer each time.
var backoff = func(n int) time.Duration { return time.Duration(n*n) * 2 * time.Second }

// file brings one file here, whole and checked.
func (f *fetcher) file(ctx context.Context, w File, most int64) (File, error) {
	if w.SHA256 != "" {
		if sum, err := hashFile(f.at(w.Path)); err == nil && sum == w.SHA256 {
			f.done += sizeOf(f.at(w.Path))
			return File{Path: w.Path, Size: sizeOf(f.at(w.Path)), SHA256: sum}, nil
		}
	}
	if err := os.MkdirAll(filepath.Dir(f.at(w.Path)), 0o755); err != nil {
		return File{}, err
	}
	var err error
	for n := 1; ; n++ {
		if err = f.attempt(ctx, w, most); err == nil {
			break
		}
		if ctx.Err() != nil {
			return File{}, ctx.Err()
		}
		if n == attempts || isRefused(err) {
			return File{}, err
		}
		f.say("warning", fmt.Sprintf("%s: %v; trying again", w.Path, err))
		select {
		case <-ctx.Done():
			return File{}, ctx.Err()
		case <-time.After(backoff(n)):
		}
	}
	sum, err := hashFile(f.partial(w.Path))
	if err != nil {
		return File{}, err
	}
	if w.SHA256 != "" && sum != w.SHA256 {
		_ = os.Remove(f.partial(w.Path))
		return File{}, fmt.Errorf("its checksum is not the expected one, so it was thrown away (expected %s, got %s)", w.SHA256, sum)
	}
	got := File{Path: w.Path, Size: sizeOf(f.partial(w.Path)), SHA256: sum}
	if err := os.Chmod(f.partial(w.Path), 0o444); err != nil {
		return File{}, err
	}
	return got, os.Rename(f.partial(w.Path), f.at(w.Path))
}

// stall is how long a download may bring nothing before it is started again.
var stall = time.Minute

// attempt downloads w into its partial file, going on from what is there when
// a checksum will prove the two halves belong together.
func (f *fetcher) attempt(ctx context.Context, w File, most int64) error {
	before := f.done
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, w.URL, nil)
	if err != nil {
		return errRefused{err.Error()}
	}
	req.Header.Set("User-Agent", "meshploy-fetcher")
	if f.token != "" {
		req.Header.Set("Authorization", "Bearer "+f.token)
	}
	var have int64
	if w.SHA256 != "" {
		have = sizeOf(f.partial(w.Path))
		if w.Size > 0 && have == w.Size {
			f.done += have
			return nil
		}
	}
	if have > 0 {
		req.Header.Set("Range", fmt.Sprintf("bytes=%d-", have))
	}
	resp, err := f.client.Do(req)
	if err != nil {
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err // the address may carry a signature
		}
		return err
	}
	defer resp.Body.Close()

	flags := os.O_CREATE | os.O_WRONLY | os.O_TRUNC
	switch {
	case resp.StatusCode == http.StatusPartialContent && have > 0:
		flags = os.O_CREATE | os.O_WRONLY | os.O_APPEND
	case resp.StatusCode == http.StatusOK:
		have = 0
	case resp.StatusCode == http.StatusRequestedRangeNotSatisfiable:
		_ = os.Remove(f.partial(w.Path))
		return errors.New("the part already downloaded does not fit the file")
	case resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500:
		return fmt.Errorf("the source answered %d", resp.StatusCode)
	case resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden:
		return errRefused{fmt.Sprintf("the source answered %d: it needs an access token, or its terms have to be accepted there first", resp.StatusCode)}
	case resp.StatusCode == http.StatusNotFound:
		return errRefused{"the source has no such file any more"}
	default:
		return errRefused{fmt.Sprintf("the source answered %d", resp.StatusCode)}
	}

	limit := most
	if w.Size > 0 {
		limit = min(limit, w.Size)
	}
	if resp.ContentLength > 0 {
		if have+resp.ContentLength > limit {
			return tooBig(limit)
		}
		if w.Size == 0 {
			if err := f.room(resp.ContentLength); err != nil {
				return err
			}
			f.total = max(f.total, f.done+have+resp.ContentLength)
		}
	}

	file, err := os.OpenFile(f.partial(w.Path), flags, 0o644)
	if err != nil {
		return err
	}
	defer file.Close()

	f.done += have
	timer := time.AfterFunc(stall, cancel)
	defer timer.Stop()
	body := io.LimitReader(resp.Body, limit-have+1)
	buf := make([]byte, 1<<20)
	written, looked := have, int64(0)
	for {
		n, rerr := body.Read(buf)
		if n > 0 {
			timer.Reset(stall)
			if _, err := file.Write(buf[:n]); err != nil {
				f.done = before
				return errRefused{"write to the machine's disk: " + err.Error()}
			}
			written += int64(n)
			if looked += int64(n); looked >= roomEvery {
				looked = 0
				if err := f.stillRoom(); err != nil {
					f.done = before
					file.Close()
					_ = os.Remove(f.partial(w.Path))
					return err
				}
			}
			f.done += int64(n)
			f.progress()
		}
		if errors.Is(rerr, io.EOF) {
			break
		}
		if rerr != nil {
			f.done = before
			if ctx.Err() != nil {
				return errors.New("the download stopped moving")
			}
			return errors.New("the connection was cut")
		}
	}
	if written > limit {
		f.done = before
		file.Close()
		_ = os.Remove(f.partial(w.Path))
		return tooBig(limit)
	}
	if w.Size > 0 && written < w.Size {
		f.done = before
		return errors.New("the connection was cut")
	}
	return file.Sync()
}

func tooBig(limit int64) error {
	return errRefused{"it is larger than the " + size(limit) + " it may take"}
}

// progress says how far the download is, every couple of seconds.
func (f *fetcher) progress() {
	if time.Since(f.lastSaid) < 2*time.Second {
		return
	}
	f.lastSaid = time.Now()
	f.say("progress", fmt.Sprintf("%d %d", f.done, f.total))
}

// safePath is a relative path that stays inside the model and is none of ours.
func safePath(p string) bool {
	return p != "" && !strings.ContainsAny(p, "\\\x00") && filepath.IsLocal(p) && filepath.ToSlash(filepath.Clean(p)) == p &&
		p != "." && p != manifestName && !strings.HasSuffix(p, ".partial")
}

func sizeOf(path string) int64 {
	if st, err := os.Lstat(path); err == nil && st.Mode().IsRegular() {
		return st.Size()
	}
	return 0
}

func hashFile(path string) (string, error) {
	file, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer file.Close()
	h := sha256.New()
	if _, err := io.Copy(h, file); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func diskSpace(dir string) (free, total int64, err error) {
	var st syscall.Statfs_t
	if err := syscall.Statfs(dir, &st); err != nil {
		return 0, 0, err
	}
	return int64(st.Bavail) * int64(st.Bsize), int64(st.Blocks) * int64(st.Bsize), nil
}

func size(n int64) string {
	switch {
	case n >= 1<<30:
		return fmt.Sprintf("%.1f GB", float64(n)/(1<<30))
	case n >= 1<<20:
		return fmt.Sprintf("%.0f MB", float64(n)/(1<<20))
	default:
		return fmt.Sprintf("%d bytes", n)
	}
}
