package core

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
)

// ConfigState is the result of reading and parsing a local config artifact.
type ConfigState string

const (
	ConfigMissing    ConfigState = "missing"
	ConfigValid      ConfigState = "valid"
	ConfigMalformed  ConfigState = "malformed"
	ConfigUnreadable ConfigState = "unreadable"
)

type ConfigOwner string

const (
	OwnerUnknown ConfigOwner = "unknown"
	OwnerNative  ConfigOwner = "native"
	OwnerRelay   ConfigOwner = "relay"
)

type BackupState string

const (
	BackupNone       BackupState = "none"
	BackupVerified   BackupState = "verified"
	BackupMissing    BackupState = "missing"
	BackupMismatched BackupState = "mismatched"
	BackupUnverified BackupState = "unverified"
	BackupUnreadable BackupState = "unreadable"
)

// ManagedFileHealth exposes only fixed relative paths and diagnostic states.
type ManagedFileHealth struct {
	Path         string
	Config       ConfigState
	Owner        ConfigOwner
	Tracked      bool
	Edited       bool
	Backup       BackupState
	BackupConfig ConfigState
}

// ConfigHealth summarizes the managed files and their recovery state. Files
// are sorted by relative path. ClaudeAuthConflict describes the presence of
// both authentication keys without exposing their values.
type ConfigHealth struct {
	Manifest           ConfigState
	Files              []ManagedFileHealth
	ClaudeAuthConflict bool
}

// InspectConfigHealth reads the chosen home without changing files, creating
// directories or following links below it. It never returns config values,
// raw parser errors, hashes, absolute paths or credentials.
func InspectConfigHealth(home, origin string) ConfigHealth {
	configMu.Lock()
	defer configMu.Unlock()
	p := Paths{Root: home}
	m, err := p.loadManifest()
	report := ConfigHealth{Manifest: configManifestState(m, err)}
	for _, key := range managedKeys {
		live, state := inspectArtifact(home, key)
		backup, backupConfig := inspectArtifact(home, key+BackupSuffix)
		f := ManagedFileHealth{
			Path: key, Config: state, Owner: OwnerUnknown,
			Backup: BackupNone, BackupConfig: backupConfig,
		}
		var entry *BackupEntry
		if m != nil {
			entry = m.Files[key]
		}
		f.Tracked = entry != nil
		if entry != nil && entry.Written != "" {
			f.Edited = live == nil || (hashBytes(live) != entry.Written && (!entry.HadOriginal || hashBytes(live) != entry.Original))
		}
		switch {
		case backupConfig == ConfigUnreadable:
			f.Backup = BackupUnreadable
		case backup == nil && entry != nil && entry.HadOriginal:
			f.Backup = BackupMissing
		case backup != nil && (entry == nil || !entry.HadOriginal || entry.Original == ""):
			f.Backup = BackupUnverified
		case backup != nil && hashBytes(backup) == entry.Original:
			f.Backup = BackupVerified
		case backup != nil:
			f.Backup = BackupMismatched
		}
		if state == ConfigValid {
			f.Owner = OwnerNative
			switch key {
			case claudeKey:
				doc, _ := readClaudeObject(live)
				if env := claudeEnv(doc); env != nil {
					_, hasKey := env.get("ANTHROPIC_API_KEY")
					_, hasToken := env.get("ANTHROPIC_AUTH_TOKEN")
					report.ClaudeAuthConflict = hasKey && hasToken
					if (entry != nil && entry.Written != "" && !f.Edited &&
						(!entry.HadOriginal || hashBytes(live) != entry.Original)) || p.ownsLegacyClaude(env, origin) {
						f.Owner = OwnerRelay
					}
				}
			case codexKey:
				doc, _ := parseCodex(string(live))
				if doc.block != nil || doc.root[providerKey] == ProviderID {
					f.Owner = OwnerRelay
				}
			default:
				if hasLine(string(live), RCStart) {
					f.Owner = OwnerRelay
				}
			}
		}
		report.Files = append(report.Files, f)
	}
	return report
}

func configManifestState(m *manifest, err error) ConfigState {
	switch {
	case errors.Is(err, ErrConfigUnreadable):
		return ConfigMalformed
	case err != nil:
		return ConfigUnreadable
	case m.exists:
		return ConfigValid
	default:
		return ConfigMissing
	}
}

func inspectArtifact(home, rel string) ([]byte, ConfigState) {
	if checkContainedFile(home, rel) != nil {
		return nil, ConfigUnreadable
	}
	raw, err := os.ReadFile(filepath.Join(home, filepath.FromSlash(rel)))
	if os.IsNotExist(err) {
		return nil, ConfigMissing
	}
	if err != nil {
		return nil, ConfigUnreadable
	}
	switch rel {
	case claudeKey, claudeKey + BackupSuffix:
		if len(bytes.TrimSpace(raw)) == 0 {
			return raw, ConfigMalformed
		}
		_, err = readClaudeObject(raw)
	case codexKey, codexKey + BackupSuffix:
		_, err = parseCodex(string(raw))
	}
	if err != nil {
		return raw, ConfigMalformed
	}
	return raw, ConfigValid
}
