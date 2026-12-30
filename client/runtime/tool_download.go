package clientruntime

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
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	npmMirror   = "https://registry.npmmirror.com"
	npmOfficial = "https://registry.npmjs.org"
)

var downloadHosts = map[string]bool{
	"registry.npmmirror.com": true, "npmmirror.com": true, "cdn.npmmirror.com": true,
	"registry.npmjs.org": true,
	"nodejs.org":         true, "formulae.brew.sh": true, "mirrors.tuna.tsinghua.edu.cn": true,
	"downloads.claude.ai": true, "claude.ai": true, "persistent.oaistatic.com": true,
	"store.rg-adguard.net":         true,
	"dl.delivery.mp.microsoft.com": true, "tlu.dl.delivery.mp.microsoft.com": true,
	"api.github.com": true, "raw.githubusercontent.com": true,
}

func allowedDownloadURL(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.User != nil || u.Port() != "" || u.Fragment != "" {
		return false
	}
	host := strings.ToLower(u.Hostname())
	return downloadHosts[host]
}

// allowedOverrideMirrorURL allows HTTPS URLs configured by the site operator in
// <origin>/client-dist/gui-mirrors.json (e.g. a reverse proxy or CDN). Package
// safety still relies unconditionally on OS signature verification after download.
func allowedOverrideMirrorURL(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.User != nil || u.Port() != "" || u.Fragment != "" {
		return false
	}
	host := strings.ToLower(u.Hostname())
	return host != "" && host != "localhost" && !strings.HasPrefix(host, "127.") && host != "::1"
}

// renameWithRetry tolerates antivirus software briefly holding the replaced
// file on Windows; without it a completed multi-gigabyte transfer would be
// discarded over a momentary sharing violation.
func renameWithRetry(oldpath, newpath string) error {
	var err error
	for delay := 100 * time.Millisecond; ; delay *= 2 {
		if err = os.Rename(oldpath, newpath); err == nil {
			return nil
		}
		if delay > 1600*time.Millisecond {
			return err
		}
		time.Sleep(delay)
	}
}

func newDownloadClient() *http.Client {
	return newDownloadClientWithAllow(allowedDownloadURL)
}

func newDownloadClientWithAllow(allow func(string) bool) *http.Client {
	return &http.Client{Transport: &http.Transport{Proxy: systemAwareProxy, ResponseHeaderTimeout: 15 * time.Second, TLSHandshakeTimeout: 10 * time.Second, IdleConnTimeout: 30 * time.Second}, CheckRedirect: func(r *http.Request, via []*http.Request) error {
		if len(via) >= 5 || !allow(r.URL.String()) {
			return errors.New("download redirect rejected")
		}
		return nil
	}}
}

// cachedCard mirrors the on-disk ETag sidecar. Antivirus software can block
// re-reading a freshly written file for seconds, so the in-process record from
// the download that produced the file backs the disk sidecar up while this
// downloader lives; across restarts only the sidecar is consulted.
type cachedCard struct {
	ETag   string `json:"etag"`
	SHA256 string `json:"sha256"`
}

type toolDownloader struct {
	client    *http.Client
	cache     string
	allow     func(string) bool
	versionMu sync.Mutex
	versions  map[msixProbeKey]msixProbe
	locks     sync.Map
	slots     chan struct{}
	fresh     sync.Map // cache-file path -> cachedCard
}

func (d *toolDownloader) metadata(ctx context.Context, raw string, target any) error {
	if !d.allow(raw) {
		return errors.New("download source rejected")
	}
	reqCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	r, err := http.NewRequestWithContext(reqCtx, http.MethodGet, raw, nil)
	if err != nil {
		return errors.New("download source rejected")
	}
	r.Header.Set("User-Agent", "JieshangAI-Installer/0.2")
	response, err := d.client.Do(r)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return transferFailure("metadata", raw, 0, err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return transferFailure("metadata", raw, response.StatusCode, nil)
	}
	if err := json.NewDecoder(io.LimitReader(response.Body, 8<<20)).Decode(target); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return err
	}
	return nil
}

type stalledBody struct {
	io.ReadCloser
	mu    sync.Mutex
	timer *time.Timer
}

func watchBody(body io.ReadCloser) *stalledBody {
	s := &stalledBody{ReadCloser: body}
	s.timer = time.AfterFunc(30*time.Second, func() { _ = body.Close() })
	return s
}
func (s *stalledBody) Read(p []byte) (int, error) {
	n, e := s.ReadCloser.Read(p)
	s.mu.Lock()
	if n > 0 {
		s.timer.Reset(30 * time.Second)
	}
	s.mu.Unlock()
	return n, e
}
func (s *stalledBody) Close() error {
	s.mu.Lock()
	s.timer.Stop()
	s.mu.Unlock()
	return s.ReadCloser.Close()
}

// Disk streaming, resumable with If-Range. No installer credentials are sent.
func (d *toolDownloader) file(ctx context.Context, raw, checksum string, progress func(string)) (string, error) {
	if !d.allow(raw) {
		return "", errors.New("download source rejected")
	}
	lock, _ := d.locks.LoadOrStore(raw, make(chan struct{}, 1))
	entryLock := lock.(chan struct{})
	select {
	case entryLock <- struct{}{}:
		defer func() { <-entryLock }()
	case <-ctx.Done():
		return "", ctx.Err()
	}
	if d.slots != nil {
		select {
		case d.slots <- struct{}{}:
			defer func() { <-d.slots }()
		case <-ctx.Done():
			return "", ctx.Err()
		}
	}
	if err := os.MkdirAll(d.cache, 0700); err != nil {
		return "", storageFailure("download", err)
	}
	key := sha256.Sum256([]byte(raw))
	dest := filepath.Join(d.cache, hex.EncodeToString(key[:]))
	var cached cachedCard
	if checksum == "" {
		if data, e := os.ReadFile(dest + ".json"); e == nil && json.Unmarshal(data, &cached) == nil {
			hash, e := fileDigest(dest)
			if e != nil {
				// The digest read was blocked (observed: antivirus holds freshly
				// renamed files). If this downloader wrote the file itself, its
				// in-process record stands in for the unreadable bytes.
				if mem, ok := d.fresh.Load(dest); ok && mem.(cachedCard) == cached {
					hash, e = cached.SHA256, nil
				}
			}
			if e != nil || len(hash) != 64 || hash != cached.SHA256 {
				cached.ETag = ""
			}
		}
	}
	valid := func(path string) bool {
		if checksum == "" {
			return false
		}
		f, e := os.Open(path)
		if e != nil {
			return false
		}
		defer f.Close()
		h := sha256.New()
		_, e = io.Copy(h, f)
		return e == nil && strings.EqualFold(hex.EncodeToString(h.Sum(nil)), checksum)
	}
	if valid(dest) {
		progress("正在使用已校验的下载缓存……")
		return dest, nil
	}
	part := dest + ".part"
	if valid(part) {
		if e := renameWithRetry(part, dest); e != nil {
			return "", storageFailure("download", e)
		}
		_ = os.Remove(part + ".etag")
		return dest, nil
	}
	var last error
	allowResume := true
	for attempt := 0; attempt < 2; attempt++ {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		offset := int64(0)
		etag, _ := os.ReadFile(part + ".etag")
		if allowResume && strongDownloadETag(string(etag)) {
			if st, e := os.Lstat(part); e == nil && st.Mode().IsRegular() && !runtimeLink(st) {
				offset = st.Size()
			}
		}
		r, err := http.NewRequestWithContext(ctx, http.MethodGet, raw, nil)
		if err != nil {
			return "", errors.New("download source rejected")
		}
		r.Header.Set("User-Agent", "JieshangAI-Installer/0.2")
		r.Header.Set("Accept-Encoding", "identity")
		if offset == 0 && checksum == "" && cached.ETag != "" {
			r.Header.Set("If-None-Match", cached.ETag)
		}
		if offset > 0 {
			r.Header.Set("Range", fmt.Sprintf("bytes=%d-", offset))
			r.Header.Set("If-Range", string(etag))
		}
		res, err := d.client.Do(r)
		if err != nil {
			if ctx.Err() != nil {
				return "", ctx.Err()
			}
			last = transferFailure("download", raw, 0, err)
			var failure *InstallFailure
			if errors.As(last, &failure) && !failure.Retryable {
				return "", last
			}
			continue
		}
		if res.StatusCode == http.StatusNotModified && r.Header.Get("If-None-Match") != "" {
			res.Body.Close()
			progress("正在使用已校验的官方安装包缓存……")
			return dest, nil
		}
		if res.StatusCode != http.StatusOK && res.StatusCode != http.StatusPartialContent {
			res.Body.Close()
			last = transferFailure("download", raw, res.StatusCode, nil)
			if offset > 0 && (res.StatusCode == http.StatusRequestedRangeNotSatisfiable || res.StatusCode == http.StatusPreconditionFailed) {
				allowResume = false
				_ = os.Remove(part + ".etag")
				continue
			}
			// A new source can help when a signed link expires. Repeating the
			// same URL or ignoring a rate limit only delays the switch.
			if res.StatusCode < 500 && res.StatusCode != http.StatusRequestTimeout {
				return "", last
			}
			continue
		}
		total, end := res.ContentLength, res.ContentLength
		if res.StatusCode == http.StatusPartialContent {
			var ok bool
			total, end, ok = downloadRange(res, offset)
			if !ok || (offset > 0 && res.Header.Get("ETag") != string(etag)) {
				res.Body.Close()
				allowResume = false
				_ = os.Remove(part + ".etag")
				last = transferFailure("download", raw, 0, io.ErrUnexpectedEOF)
				continue
			}
		} else {
			offset = 0
		}
		last = streamDownload(ctx, res, part, offset, end, total, progress)
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		if last != nil {
			if localTransferFailure(last) {
				return "", last
			}
			last = transferFailure("download", raw, 0, last)
			continue
		}
		if checksum != "" && !valid(part) {
			_ = os.Remove(part)
			_ = os.Remove(part + ".etag")
			return "", installFailure("integrity", "verify", "", "下载文件校验失败，请重新下载。", nil)
		}
		if err = renameWithRetry(part, dest); err != nil {
			return "", storageFailure("download", err)
		}
		if checksum == "" {
			cached.ETag = res.Header.Get("ETag")
			cached.SHA256, _ = fileDigest(dest)
			data, _ := json.Marshal(cached)
			_ = writePrivateFile(dest+".json", data)
			d.fresh.Store(dest, cached)
		}
		_ = os.Remove(part + ".etag")
		return dest, nil
	}
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	return "", last
}

func strongDownloadETag(s string) bool {
	return len(s) >= 2 && s[0] == '"' && s[len(s)-1] == '"' && !strings.ContainsAny(s[1:len(s)-1], "\"\r\n")
}

// Return the whole representation size and the exclusive end of this response.
// A valid but incomplete 206 must never be published as an installer.
func downloadRange(res *http.Response, offset int64) (total, end int64, ok bool) {
	value, ok := strings.CutPrefix(res.Header.Get("Content-Range"), "bytes ")
	if !ok {
		return 0, 0, false
	}
	span, size, ok := strings.Cut(value, "/")
	first, last, dash := strings.Cut(span, "-")
	if !ok || !dash {
		return 0, 0, false
	}
	start, err1 := strconv.ParseInt(first, 10, 64)
	lastByte, err2 := strconv.ParseInt(last, 10, 64)
	total, err3 := strconv.ParseInt(size, 10, 64)
	if err1 != nil || err2 != nil || err3 != nil || start != offset || lastByte < start || lastByte >= total {
		return 0, 0, false
	}
	end = lastByte + 1
	return total, end, res.ContentLength < 0 || res.ContentLength == end-start
}

func streamDownload(ctx context.Context, res *http.Response, part string, offset, end, total int64, progress func(string)) error {
	body := watchBody(res.Body)
	defer body.Close()
	flag := os.O_WRONLY | os.O_APPEND
	if offset == 0 {
		flag = os.O_WRONLY | os.O_CREATE | os.O_TRUNC
	}
	if st, err := os.Lstat(part); err == nil && (!st.Mode().IsRegular() || runtimeLink(st)) {
		return storageFailure("download", os.ErrPermission)
	}
	f, err := os.OpenFile(part, flag, 0o600)
	if err != nil {
		return storageFailure("download", err)
	}
	defer f.Close()
	if offset > 0 {
		if st, err := f.Stat(); err != nil || st.Size() != offset {
			return storageFailure("download", errors.New("partial file changed"))
		}
	}
	if err = writePrivateFile(part+".etag", []byte(res.Header.Get("ETag"))); err != nil {
		return storageFailure("download", err)
	}
	read := offset
	started := time.Now()
	lastUpdate := time.Time{}
	buf := make([]byte, 128<<10)
	for {
		n, e := body.Read(buf)
		if err := ctx.Err(); err != nil {
			return err
		}
		if n > 0 {
			if end >= 0 && int64(n) > end-read {
				_ = os.Remove(part + ".etag")
				return io.ErrUnexpectedEOF
			}
			if _, err = f.Write(buf[:n]); err != nil {
				return storageFailure("download", err)
			}
			read += int64(n)
			if lastUpdate.IsZero() || time.Since(lastUpdate) >= 300*time.Millisecond {
				elapsed := time.Since(started).Seconds()
				speed := 0.0
				if elapsed > 0.05 {
					speed = float64(read-offset) / elapsed / (1 << 20)
				}
				line := fmt.Sprintf("正在下载：%.1f MB", float64(read)/(1<<20))
				if total > 0 {
					pct := int(float64(read) * 100 / float64(total))
					line = fmt.Sprintf("正在下载：%.1f / %.1f MB（%d%%）", float64(read)/(1<<20), float64(total)/(1<<20), pct)
				}
				progress(line + " · " + strconv.FormatFloat(speed, 'f', 1, 64) + " MB/s")
				lastUpdate = time.Now()
			}
		}
		if e != nil {
			if err = f.Close(); err != nil {
				return storageFailure("download", err)
			}
			if e != io.EOF {
				return e
			}
			if read == 0 || (total >= 0 && read != total) {
				return io.ErrUnexpectedEOF
			}
			return nil
		}
	}
}
