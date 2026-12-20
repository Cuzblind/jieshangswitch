# Optional read-only support view. Ignore unrelated apps, other users, paths,
# event text and deployment IDs. Historical events are not a live diagnosis.
$ErrorActionPreference='Stop';
$WarningPreference='SilentlyContinue';
try {
  $sid=[System.Security.Principal.WindowsIdentity]::GetCurrent().User.Value;
  $filter=@{LogName='Microsoft-Windows-AppXDeploymentServer/Operational';Level=2,3;StartTime=(Get-Date).AddDays(-7);UserID=$sid};
  $events=@(Get-WinEvent -FilterHashtable $filter -MaxEvents 600 -ErrorAction Stop);
  $ids=@{};
  foreach ($e in $events) {
    $id=[string]$e.ActivityId;
    if (!$id -or $id -eq [guid]::Empty.ToString()) {continue};
    $text=[string]$e.Message;
    $codex=$text -match '(?<![\w.-])OpenAI\.Codex(?:_|(?![\w.-]))';
    $claude=$text -match '(?<![\w.-])(?:AnthropicPBC\.Claude(?:_|(?![\w.-]))|Claude_\d+\.\d+\.)';
    if ($codex -and $claude) { $ids[$id]=''; continue };
    $app=if($codex){'Codex'}elseif($claude){'Claude'}else{''};
    if ($app) { if ($ids.ContainsKey($id) -and $ids[$id] -ne $app) { $ids[$id]='' } else { $ids[$id]=$app } }
  };
  $count=0;
  foreach ($e in $events) {
    $app=$ids[[string]$e.ActivityId];
    if (!$app) {continue};
    $safe=@([regex]::Matches([string]$e.Message,'(?i)\b(?:0x[0-9a-f]{8}|windows\.(?:appExecutionAlias|service|firewallRules|protocol|appExtension|repositoryExtension|fullTrustProcess|fileTypeAssociation|startupTask|comServer|fileExplorerContextMenus|appUriHandler))\b') | ForEach-Object { $_.Value } | Select-Object -Unique -First 8);
    if (!$safe.Count) {continue};
    Write-Output ($e.TimeCreated.ToString('MM-dd HH:mm:ss')+' '+$app+' '+($safe -join ' '));
    $count++;
    if ($count -ge 10) {break}
  };
  if (!$count) {exit 1}
} catch { exit 1 };
exit 0
