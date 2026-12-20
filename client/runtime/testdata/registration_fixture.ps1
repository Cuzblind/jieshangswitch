# No live app, process, event log or deployment is used in these fixtures.
$ErrorActionPreference='Stop'
$script:probes=0
$script:deploys=0
$script:opens=0
$script:checks=0
$script:fixture=$env:JAI_REG_TEST
$script:current='26.1209.5187.0'
$script:suffix='abcdefghijklm'
$env:SystemRoot='/mock'
function Start-Sleep { param($Milliseconds) }
function Get-AppxPackage {
  param($Name,$ErrorAction)
  if ($ErrorAction -ne 'Stop' -or $Name -notin 'Claude','AnthropicPBC.Claude','OpenAI.Codex') {throw 'wrong query'}
  if ($Name -eq 'Claude' -and $fixture -ne 'direct') { return }
  if ($Name -eq 'AnthropicPBC.Claude' -and $fixture -eq 'direct') { return }
  $script:probes++
  if ($fixture -eq 'missing' -or ($fixture -eq 'temporary' -and $probes -eq 1)) { return }
  if ($fixture -eq 'query') { throw 'PRIVATE device error' }
  $publisher = if ($Name -eq 'OpenAI.Codex') {'CN=50BDFD77-8903-4850-9FFE-6E8522F64D5B'} elseif ($Name -eq 'Claude') {
    'CN="Anthropic, PBC", O="Anthropic, PBC", L=San Francisco, S=California, C=US, SERIALNUMBER=4860621, OID.2.5.4.15=Private Organization, OID.1.3.6.1.4.1.311.60.2.1.2=Delaware, OID.1.3.6.1.4.1.311.60.2.1.3=US'
  } else {'CN=0ed83b57-1fa9-465c-98f8-41f190d0df7f'}
  if ($fixture -eq 'foreign') { $publisher='CN=PRIVATE' }
  $v = if (($fixture -eq 'swap' -and $probes -gt 1) -or ($fixture -eq 'afterSwap' -and $deploys -gt 0)) {'27.1.0.0'} else {$current}
  $full=$Name+'_'+$v+'_x64__'+$suffix
  $location='C:\Program Files\WindowsApps\'+$full
  if ($fixture -eq 'path') { $location='C:\Users\PRIVATE\'+$full }
  $status='NeedsRemediation'
  if ($fixture -in 'normal','legacy','temporary','noTile','hidden','shell','noList','startFailure','open' -or ($deploys -gt 0 -and $fixture -ne 'pending') -or ($fixture -eq 'selfHeal' -and $probes -gt 1)) { $status='Ok' }
  if ($fixture -eq 'disabled') { $status='Disabled' }
  $p=[PSCustomObject]@{Name=$Name;Publisher=$publisher;Version=[version]$v;PackageFamilyName=$Name+'_'+$suffix;PackageFullName=$full;InstallLocation=$location;IsDevelopmentMode=($fixture -eq 'dev');Status=$status}
  $p | Add-Member NoteProperty IsPartiallyStaged ($fixture -eq 'staged')
  $p | Add-Member NoteProperty IsFramework ($fixture -eq 'framework')
  $p | Add-Member NoteProperty IsResourcePackage ($fixture -eq 'resource')
  if ($fixture -eq 'move' -and $deploys -gt 0) { $p.InstallLocation='D:\WindowsApps\'+$full }
  if ($fixture -eq 'movedBeforeConfirm') { $p.InstallLocation='D:\WindowsApps\'+$full }
  $script:lastPackage=$p
  $p
  if ($fixture -eq 'multiple') { $p }
}
function Get-AppxPackageManifest {
  param($Package,$ErrorAction)
  if ($Package -ne $script:lastPackage.PackageFullName -or $ErrorAction -ne 'Stop') {throw 'unexpected package'}
  $Package=$script:lastPackage
  if ($fixture -eq 'noManifest') { throw 'PRIVATE manifest' }
  $exe=if($Package.Name -eq 'OpenAI.Codex'){if ($fixture -eq 'legacy') {'app\Codex.exe'} else {'app\ChatGPT.exe'}}else{'app\Claude.exe'}
  if ($fixture -eq 'helper') {$exe='app\Other.exe'}
  $id=if ($fixture -eq 'badId') {'App!PRIVATE'} else {'App'}
  $publisher=if($fixture -eq 'wrongManifest'){'PRIVATE'}else{$Package.Publisher}
  $visible=if($fixture -eq 'hidden'){'none'}else{'default'}
  $alias=''
  if ($fixture -in 'direct','ambiguous') {
    $aliasVisibility=if($fixture -eq 'direct'){'none'}else{'default'}
    $alias='<Application Id="ClaudeDirect" Executable="app\Claude.exe"><uap:VisualElements AppListEntry="'+$aliasVisibility+'"/></Application>'
    $id='Claude'
  }
  $pkg=[xml]('<Package xmlns:uap="http://schemas.microsoft.com/appx/manifest/uap/windows10"><Identity Name="'+$Package.Name+'" Publisher="'+[Security.SecurityElement]::Escape($publisher)+'" Version="'+$Package.Version+'"/><Applications>'+$alias+'<Application Id="Helper" Executable="app\Helper.exe"/><Application Id="'+$id+'" Executable="'+$exe+'"><uap:VisualElements AppListEntry="'+$visible+'"/></Application></Applications></Package>')
  $pkg
}
function Get-StartApps {
  param($ErrorAction)
  if ($fixture -eq 'startFailure') { throw 'PRIVATE lookup' }
  if ($fixture -eq 'noList') { return }
  [pscustomobject]@{AppID='Others_abcdefghijklm!App'}
  if ($fixture -eq 'direct') { [pscustomobject]@{AppID='Claude_'+$suffix+'!Claude'}; return }
  if ($fixture -notin 'shell','noTile','hidden' -or $deploys -gt 0) {
    foreach ($n in 'OpenAI.Codex','Claude','AnthropicPBC.Claude') {[pscustomobject]@{AppID=$n+'_'+$suffix+'!App'}}
  }
}
function New-Object {
  param($ComObject)
  if ($ComObject -ne 'Shell.Application') { throw 'bad COM request' }
  $obj=[pscustomobject]@{}
  $obj | Add-Member ScriptMethod NameSpace {
    param($n)
    if($n -ne 'shell:AppsFolder'){throw 'wrong namespace'}
    $folder=[pscustomobject]@{}
    $folder | Add-Member ScriptMethod ParseName {param($id) if ($script:fixture -eq 'shell') {return 'present'}}
    return $folder
  }
  return $obj
}
function Get-Process {
  param($ErrorAction)
  $script:checks++
  if ($fixture -eq 'emptyProcesses') { return }
  if ($fixture -eq 'noProcesses') { throw 'PRIVATE' }
  if ($fixture -eq 'running' -or ($fixture -eq 'startsDuring' -and $checks -eq 2)) { [pscustomobject]@{ProcessName='ChatGPT'} }
  [pscustomobject]@{ProcessName='Other'}
}
function Add-AppxPackage {
  param([switch]$Register,[switch]$DisableDevelopmentMode,$Path,$ErrorAction)
  $script:deploys++
  $app=if($env:JAI_REG_APP -eq 'codex'){'OpenAI.Codex'}elseif($fixture -eq 'direct'){'Claude'}else{'AnthropicPBC.Claude'}
  $wanted='C:\Program Files\WindowsApps\'+$app+'_'+$current+'_x64__'+$suffix+'\AppxManifest.xml'
  if (!$Register -or !$DisableDevelopmentMode -or $ErrorAction -ne 'Stop' -or $Path -ne $wanted -or $args.Count -or $deploys -gt 1) { throw 'bad registration call' }
  if ($fixture -eq 'fail') {throw 'PRIVATE C:\Users\AnyName 0x80073CF6 0x80070005 0x80070005'}
  if ($fixture -eq 'generic') {throw 'PRIVATE 0x80073CF6'}
  if ($fixture -eq 'disk') {throw 'PRIVATE 0x80070070'}
  if ($fixture -eq 'admin') {throw 'PRIVATE 0x80073d28'}
  if ($fixture -eq 'service') {throw 'PRIVATE 0x80073CF6 0x80070422'}
  if ($fixture -eq 'locked') {throw 'PRIVATE 0x80070020'}
  if ($fixture -eq 'dependency') {throw 'PRIVATE 0x80073CF3'}
}
function Start-Process {
  param($FilePath,$ArgumentList,$ErrorAction)
  $script:opens++
  if ($ArgumentList -ne 'shell:AppsFolder\OpenAI.Codex_abcdefghijklm!App' -or $ErrorAction -ne 'Stop' -or $FilePath -notmatch 'explorer\.exe$') {throw 'wrong launch target'}
}
