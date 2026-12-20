package clientruntime

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

func TestAppxAliasDenialReadsOnlyThisFailure(t *testing.T) {
	const denied = "windows.appExecutionAlias 0x80070005"
	for _, tc := range []struct {
		input string
		want  bool
	}{
		{"JIESHANGAI_APPX_ERROR: 0x80073CF6 " + denied + "\nJIESHANGAI_ELEVATION_FAILED exit=3", true},
		{"JIESHANGAI_APPX_USER: 0x80070005 WINDOWS.APPEXECUTIONALIAS", true},
		{"JIESHANGAI_APPX_USER: 0x80073CF6\n0x80070005 WINDOWS.APPEXECUTIONALIAS", true},
		{"0x80073CF6 windows.appExecutionAlias\nwindows.service 0x80070005", false},
		{"0x80070005", false},
		{"0x80073cf6 windows.appexecutionalias 0x80073D02", false},
		{denied + "\nJIESHANGAI_APPX_ERROR: 0x80073CF6 windows.service 0x80070005", false},
		{"JIESHANGAI_APPX_ERROR: 0x800B0109 " + denied, false},
	} {
		f := processFailure("install", "rg-adguard", tc.input, errors.New("failed"))
		calls := 0
		f.checkAliasAccess(t.Context(), func(ctx context.Context) (string, error) {
			calls++
			deadline, ok := ctx.Deadline()
			if !ok || time.Until(deadline) > 4*time.Second {
				t.Fatal("unbounded check")
			}
			return "JAIACL no-both entries user-only", nil
		})
		if f.AppxAliasDenied != tc.want || calls != map[bool]int{true: 1, false: 0}[tc.want] {
			t.Fatal(tc.input, f, calls)
		}
		if tc.want && (f.Code != "permission" || f.AppxParentAccess != "no-both" || f.AppxProfileAccess != "user-only" || f.AppxAliasAccess != "entries" || f.Retryable || !strings.Contains(f.Message, "别名") || appxNeedsElevation(tc.input)) {
			t.Fatal("wrong alias failure", tc.input, f)
		}
	}
	m := isolatedWindowsTools(t)
	f := processFailure("install", "rg-adguard", "JIESHANGAI_APPX_ERROR: 0x80073CF6 "+denied, errors.New("failed"))
	f.checkAliasAccess(t.Context(), func(context.Context) (string, error) { return "JAIACL no-both PRIVATE", nil })
	if f.AppxParentAccess != "unknown" || f.AppxAliasAccess != "unknown" {
		t.Fatal("trusted malformed ACL output")
	}
	f.checkAliasAccess(t.Context(), func(context.Context) (string, error) { return "JAIACL no-both entries user-only", nil })
	m.beginComponent("codex", "gui", newCodex)
	m.componentError("codex", "gui", f)
	saved := newToolManager().state("codex")
	if !saved.needsGUIRecheck() || saved.GUIInstall.Failure.AppxParentAccess != "no-both" || !saved.GUIInstall.Failure.AppxAliasDenied || !strings.Contains(m.diagnostics("codex"), "no-both") {
		t.Fatal("lost alias details")
	}
}

func TestAppxAliasReadOnlyPowerShell(t *testing.T) {
	for _, illegal := range []string{"icacls", "set-acl", "takeown", "setaccessrule", "addaccessrule", "-recurse", "-verb", "start-process", "set-item", "get-childitem", "writeall", "remove-item"} {
		if strings.Contains(strings.ToLower(aliasAccessScript), illegal) {
			t.Fatal("unexpected change", illegal)
		}
	}
	// Use synthetic security descriptors. Never access a real user's profile or permissions.
	fixtureScript := strings.NewReplacer(
		"[Environment]::GetFolderPath([Environment+SpecialFolder]::UserProfile)", "'C:\\TEMP'",
		"[Environment]::GetFolderPath([Environment+SpecialFolder]::LocalApplicationData)", "'C:\\FAKE'",
		"[System.Security.Principal.WindowsIdentity]::GetCurrent().User.Value", "'PRIVATE'",
	).Replace(aliasAccessScript)
	body := `
function Get-Item {
  param($LiteralPath,[switch]$Force,$ErrorAction)
  if($LiteralPath -eq 'C:\FAKE'){return [pscustomobject]@{PSIsContainer=$true;Attributes=[IO.FileAttributes]::Directory}}
  if($LiteralPath -notin 'C:\TEMP','C:\FAKE\Microsoft','C:\FAKE\Microsoft\WindowsApps'){throw 'invalid path'}
  $script:reads++
  if($fixture -eq 'missing'){throw [System.Management.Automation.ItemNotFoundException]::new()}
  $attributes=if($fixture -eq 'link'){[IO.FileAttributes]::ReparsePoint}else{[IO.FileAttributes]::Directory}
  [pscustomobject]@{PSIsContainer=$true;Attributes=$attributes}
}
function Get-Acl {
  param($LiteralPath,$ErrorAction)
  if($fixture -eq 'denied'){throw 'PRIVATE'}
  $o=[pscustomobject]@{dir=$LiteralPath;AreAccessRulesProtected=($fixture -ne 'unprotected')}
  $o | Add-Member ScriptMethod GetAccessRules {
   param($explicit,$inherited,$kind)
   if (!$explicit -or !$inherited -or $kind -ne [System.Security.Principal.SecurityIdentifier]){throw 'invalid scope'}
   if($this.dir -eq 'C:\TEMP') {
     [pscustomobject]@{AccessControlType='Allow';IdentityReference=@{Value='PRIVATE'}; IsInherited=$false; InheritanceFlags=3; PropagationFlags=0; FileSystemRights=2032127}
     return
   }
   [pscustomobject]@{AccessControlType='Allow';IdentityReference=@{Value='PRIVATE'}}
   $leaf=$this.dir.EndsWith('WindowsApps')
   if($leaf -or $fixture -in 'full','admins'){[pscustomobject]@{AccessControlType='Allow';IdentityReference=@{Value='S-1-5-32-544'}}}
   if($leaf -or $fixture -in 'full','system'){[pscustomobject]@{AccessControlType='Allow';IdentityReference=@{Value='S-1-5-18'}}}
   [pscustomobject]@{AccessControlType='Deny';IdentityReference=@{Value='S-1-5-18'}}
  }
  $o
}
foreach ($fixture in 'full','neither','admins','system','denied','link','missing','unprotected') {
 $script:reads=0
 $result=& {
` + fixtureScript + `
 }
 Write-Output ($result+' '+$reads)
}
`
	out := strings.ReplaceAll(runAppxFixture(t, body, 0), "\r", "")
	if out != strings.Join([]string{
		"JAIACL entries entries user-only 3",
		"JAIACL no-both entries user-only 3",
		"JAIACL no-system entries user-only 3",
		"JAIACL no-admins entries user-only 3",
		"JAIACL unknown unknown unknown 2",
		"JAIACL skipped unknown skipped 2",
		"JAIACL missing unknown missing 2",
		"JAIACL no-both entries no-both 3",
	}, "\n") {
		t.Fatal(out)
	}
}
