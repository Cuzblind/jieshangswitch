# Shared by the desktop engine and the offline helper. Only two fixed app
# names and three operations are accepted. Never output exceptions or paths.
$ErrorActionPreference = 'Stop';
$ProgressPreference = 'SilentlyContinue';
$WarningPreference = 'SilentlyContinue';
$agent = $env:JAI_REG_APP;
$mode = $env:JAI_REG_MODE;
$version = '-';
$codes = '-';
$receipt = '-';
$pub = @{
  'OpenAI.Codex' = 'cn=50bdfd77-8903-4850-9ffe-6e8522f64d5b';
  'AnthropicPBC.Claude' = 'cn=0ed83b57-1fa9-465c-98f8-41f190d0df7f';
  'Claude' = 'cn=#anthropic, pbc#, o=#anthropic, pbc#, l=san francisco, s=california, c=us, serialnumber=4860621, oid.2.5.4.15=private organization, oid.1.3.6.1.4.1.311.60.2.1.2=delaware, oid.1.3.6.1.4.1.311.60.2.1.3=us'.Replace([char]35,[char]34)
};
function Get-Registration {
  $names = if ($agent -eq 'codex') { 'OpenAI.Codex' } else { 'Claude','AnthropicPBC.Claude' };
  $list = @(foreach ($name in $names) { Get-AppxPackage -Name $name -ErrorAction Stop });
  if (!$list.Count) { return @{state='missing'} };
  if ($list.Count -ne 1) { return @{state='multiple'} };
  $p = $list[0];
  $v = [string]$p.Version;
  $family = [string]$p.PackageFamilyName;
  $full = [string]$p.PackageFullName;
  $root = [string]$p.InstallLocation;
  if ($p.Name -notin $names -or $p.Publisher -ne $pub[$p.Name] -or $p.IsDevelopmentMode -ne $false -or
      $p.IsPartiallyStaged -or $p.IsFramework -or $p.IsResourcePackage -or
      $v -notmatch '^\d{1,5}(\.\d{1,5}){3}$' -or $family -notmatch ('^'+[regex]::Escape($p.Name)+'_[a-z0-9]{13}$') -or
      $full -notmatch ('^'+[regex]::Escape($p.Name+'_'+$v)+'_(x64|x86|arm64|arm|neutral)__'+$family.Split('_')[-1]+'$') -or
      $root -notmatch ('^[a-z]:\\(?:Program Files\\)?WindowsApps\\'+[regex]::Escape($full)+'$')) { return @{state='unverified'} };
  $script:version = $v;
  if ([string]$p.Status -notin 'Ok','NeedsRemediation') { return @{state='system'} };
  $xml = (Get-AppxPackageManifest -Package $full -ErrorAction Stop).Package;
  $id = $xml.Identity;
  if ($id.Name -ne $p.Name -or $id.Publisher -ne $p.Publisher -or $id.Version -ne $v) { return @{state='unverified'} };
  $exe = if ($agent -eq 'codex') {'(?:Codex|ChatGPT)'} else {'Claude'};
  # Claude and its hidden ClaudeDirect alias point to the very same exe.
  $entries = @($xml.Applications.Application | Where-Object { $_.Executable -match ('(?:^|[\\/])'+$exe+'\.exe$') -and $_.Id -match '^[a-z0-9._-]+$' });
  $apps = @($entries | Where-Object { $_.VisualElements.AppListEntry -ne 'none' });
  if ($entries.Count -and !$apps.Count) { return @{state='unknown'} };
  if ($apps.Count -ne 1) { return @{state='unverified'} };
  $target = $family+'!'+$apps[0].Id;
  # Bind consent to the same approved installation root, without logging a path.
  $drive = $root.Substring(0,1).ToUpperInvariant();
  $location = if ($root -match '^[a-z]:\\Program Files\\') {'P'} else {'R'};
  $script:receipt = $full+'!'+$apps[0].Id+'!'+$drive+$location;
  $data = @{state='issue'; full=$full; target=$target; root=$root; name=[IO.Path]::GetFileNameWithoutExtension(($apps[0].Executable -split '[\\/]')[-1])};
  if ([string]$p.Status -eq 'Ok') {
    $ids = @(Get-StartApps -ErrorAction Stop | ForEach-Object { $_.AppID });
    if ($ids -contains $target) { $data.state='ok' }
    elseif (!$ids.Count) { $data.state='unknown' }
    else {
      # An unlisted app may still have a working shell activation target.
      $folder = (New-Object -ComObject Shell.Application).NameSpace('shell:AppsFolder');
      if (!$folder) { $data.state='unknown' }
      elseif ($folder.ParseName($target)) { $data.state='ok' }
    }
  };
  return $data
};
function Test-Running($app) {
  $processes = @(Get-Process -ErrorAction Stop);
  if (!$processes.Count) { throw 'process check unavailable' };
  return @($processes | Where-Object { $_.ProcessName -eq $app.name }).Count -gt 0
};
function Invoke-Registration {
  if ($agent -notin 'codex','claude' -or $mode -notin 'check','repair','open') { return 'unverified' };
  $first = Get-Registration;
  if ($first.state -eq 'missing') { Start-Sleep -Milliseconds 500; $first = Get-Registration };
  if ($mode -eq 'open' -and $first.state -eq 'ok') {
    Start-Process -FilePath (Join-Path $env:SystemRoot 'explorer.exe') -ArgumentList ('shell:AppsFolder\'+$first.target) -ErrorAction Stop;
    return 'opened'
  };
  if ($first.state -ne 'issue' -or $mode -ne 'repair') { return $first.state };
  if ($env:JAI_REG_EXPECTED -and $env:JAI_REG_EXPECTED -ne $script:receipt) { return 'changed' };
  if (Test-Running $first) { return 'busy' };
  Start-Sleep -Milliseconds 500;
  $now = Get-Registration;
  if ($now.state -ne 'issue' -or $now.full -ne $first.full -or $now.target -ne $first.target -or $now.root -ne $first.root) { return 'changed' };
  if (Test-Running $now) { return 'busy' };
  $file = $now.root+'\AppxManifest.xml';
  try {
    Add-AppxPackage -Register -DisableDevelopmentMode -Path $file -ErrorAction Stop | Out-Null
  } catch {
    $detail = [string]$_.ErrorDetails.Message;
    $ex = $_.Exception;
    for ($j=0;$ex -and $j -lt 4;$j++) {
      $detail += ' '+$ex.Message+(' 0x{0:X8}' -f $ex.HResult);
      $ex = $ex.InnerException
    };
    $hr = @([regex]::Matches($detail,'(?i)\b0x[0-9a-f]{8}\b') | ForEach-Object { $_.Value } | Where-Object { $_ -notin '0x00000000','0x80131500','0x80131501' } | Select-Object -Unique -First 6);
    if ($hr.Count) { $script:codes=$hr -join ',' };
    return 'failed'
  };
  for ($i=0;$i -lt 4;$i++) {
    Start-Sleep -Milliseconds 750;
    $after = Get-Registration;
    if ($after.state -eq 'ok' -and $after.full -eq $now.full -and $after.target -eq $now.target -and $after.root -eq $now.root) { return 'repaired' }
  };
  return 'pending'
};
try { $result = Invoke-Registration } catch { $result = 'unknown' };
# The portable helper prints a localized summary instead of the protocol record.
Write-Output ('JAI '+$result+' '+$version+' '+$codes+' '+$receipt);
