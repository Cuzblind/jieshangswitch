package clientruntime

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"time"
)

// A Store URL can expire between an AppX failure and a user-initiated retry.
// Store only a cache key, never a signed URL, a path, or an installation grant.
// This receipt is a hint. Recheck the bytes and the manifest on reuse; the
// normal installed-family checks and Windows signature verification still run.
type msixRetry struct {
	Key, Digest, Agent, Arch, Target string
	Size                             int64
	Saved                            time.Time
}

var msixCacheKey = regexp.MustCompile("^[a-f0-9]{64}$")

func (m *toolManager) msixRetryPath(agent string) string {
	return filepath.Join(m.download.cache, agent+".msix-retry.json")
}

func (m *toolManager) forgetMSIXRetry(agent string) {
	if !validAgent(agent) {
		return
	}
	path := m.msixRetryPath(agent)
	if st, err := os.Lstat(path); err == nil && st.Mode().IsRegular() && !runtimeLink(st) {
		_ = os.Remove(path)
	}
}

func (m *toolManager) rememberMSIXRetry(agent, target, path string, failure *InstallFailure) {
	if !validAgent(agent) || failure == nil || failure.Stage != "install" {
		return
	}
	if failure.Code != "permission" && failure.Code != "registration" && failure.Code != "busy" {
		m.forgetMSIXRetry(agent)
		return
	}
	key := filepath.Base(path)
	if !msixCacheKey.MatchString(key) || filepath.Join(m.download.cache, key) != path {
		return
	}
	st, err := os.Lstat(path)
	if err != nil || runtimeLink(st) || !st.Mode().IsRegular() || st.Size() == 0 {
		return
	}
	sum, err := fileDigestOnce(path)
	if err != nil {
		return
	}
	b, err := json.Marshal(msixRetry{Key: key, Digest: sum, Agent: agent, Arch: m.arch,
		Target: target, Size: st.Size(), Saved: time.Now().UTC()})
	if err == nil {
		_ = writePrivateFile(m.msixRetryPath(agent), b)
	}
}

func (m *toolManager) msixRetryCandidate(agent, target string, progress func(string)) winGUICandidate {
	return winGUICandidate{
		Source: "local", DiagSource: "local",
		Resolve: func(ctx context.Context) (string, guiRelease, bool, error) {
			if !validAgent(agent) || ctx.Err() != nil {
				return "", guiRelease{}, false, ctx.Err()
			}
			record := m.msixRetryPath(agent)
			st, err := os.Lstat(record)
			if err != nil || !st.Mode().IsRegular() || runtimeLink(st) || st.Size() > 4096 {
				return "", guiRelease{}, false, nil
			}
			b, err := os.ReadFile(record)
			var r msixRetry
			if err != nil || json.Unmarshal(b, &r) != nil || r.Agent != agent || r.Arch != m.arch || r.Target != target ||
				!msixCacheKey.MatchString(r.Key) || !msixCacheKey.MatchString(r.Digest) || r.Size <= 0 ||
				time.Since(r.Saved) < 0 || time.Since(r.Saved) > 24*time.Hour {
				return "", guiRelease{}, false, nil
			}
			path := filepath.Join(m.download.cache, r.Key)
			st, err = os.Lstat(path)
			if err != nil || !st.Mode().IsRegular() || runtimeLink(st) || st.Size() != r.Size {
				return "", guiRelease{}, false, nil
			}
			if progress != nil {
				progress("正在校验上次的安装包……")
			}
			sum, err := fileDigestOnce(path)
			if err != nil || sum != r.Digest || ctx.Err() != nil {
				return "", guiRelease{}, false, ctx.Err()
			}
			return path, guiRelease{}, true, nil
		},
	}
}
