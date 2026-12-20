# Read only. Inventory of allow entries, not an effective-access test.
# Never enumerate filenames, change a DACL or return account IDs or paths.
$ErrorActionPreference='Stop';
$WarningPreference='SilentlyContinue';
$ProgressPreference='SilentlyContinue';
function Test-LocalDirectory($path) {
  $item=Get-Item -LiteralPath $path -Force -ErrorAction Stop;
  return ($item.PSIsContainer -and !($item.Attributes -band [IO.FileAttributes]::ReparsePoint))
};
function Read-AliasFolder($path,$checkProfile) {
  try {
    if (!(Test-LocalDirectory $path)) {return 'skipped'};
    $acl=Get-Acl -LiteralPath $path -ErrorAction Stop;
    $rules=@($acl.GetAccessRules($true,$true,[System.Security.Principal.SecurityIdentifier]));
    $system=$false;
    $admins=$false;
    foreach ($rule in $rules) {
      if ([string]$rule.AccessControlType -ne 'Allow') {continue};
      if ($rule.IdentityReference.Value -eq 'S-1-5-18') { $system=$true };
      if ($rule.IdentityReference.Value -eq 'S-1-5-32-544') { $admins=$true };
      if ($checkProfile -and $acl.AreAccessRulesProtected -and $rules.Count -eq 1 -and !$rule.IsInherited -and [int]$rule.InheritanceFlags -eq 3 -and [int]$rule.PropagationFlags -eq 0 -and [int]$rule.FileSystemRights -eq 2032127 -and $rule.IdentityReference.Value -eq [System.Security.Principal.WindowsIdentity]::GetCurrent().User.Value) {
        return 'user-only'
      }
    };
    if (!$system -and !$admins) {return 'no-both'};
    if (!$system) {return 'no-system'};
    if (!$admins) {return 'no-admins'};
    return 'entries'
  } catch [System.Management.Automation.ItemNotFoundException] {
    return 'missing'
  } catch { return 'unknown' }
};
$profileAccess='unknown';
$parent='unknown';
$aliases='unknown';
try {
  $userRoot=[Environment]::GetFolderPath([Environment+SpecialFolder]::UserProfile);
  if ($userRoot -match '^[A-Za-z]:\\.+') { $profileAccess=Read-AliasFolder $userRoot $true }
} catch {};
try {
  $base=[Environment]::GetFolderPath([Environment+SpecialFolder]::LocalApplicationData);
  if ($base -match '^[A-Za-z]:\\.+' -and (Test-LocalDirectory $base)) {
    $dir=$base+'\Microsoft';
    $parent=Read-AliasFolder $dir $false;
    if ($parent -in 'no-both','no-system','no-admins','entries') {
      $aliases=Read-AliasFolder ($dir+'\WindowsApps') $false
    }
  }
} catch {};
Write-Output ('JAIACL '+$parent+' '+$aliases+' '+$profileAccess);
