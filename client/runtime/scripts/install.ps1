# 接上AI · Windows 安装脚本草稿（本地，不部署）
#
# 正式形态：irm https://jieshangai.com/i/{token} | iex
# 管道本身看不到网址。服务端接入前，助手种类和短期凭证从下面几处读取
# （先到先用，空着的才用下一处）：
#   1. 环境变量 RELAY_AGENT、RELAY_TOKEN
#   2. 用 -File 运行时的第一个参数：完整网址，或查询串 agent=claude&token=...
#   3. RELAY_INSTALL_URL
#   4. RELAY_QUERY，其次 QUERY_STRING
# 写入配置的内容默认就是这份短期凭证（可假）。若已设置 RELAY_SECRET，则改写它。
# 网关 /i/{token} 下发时注入 RELAY_CLAIM=1 与 RELAY_SITE_ORIGIN：脚本向
# POST /api/install/claim 领取一次连接凭证，向 /api/install/progress 回报进度，
# 最后用 GET /v1/models 测一次连接。
# 这些值都不会打到屏幕上。
# iex 跑在当前窗口里，所以 Codex 的连接会留在这个窗口；-File 是子进程，关了就没了。
# 设了 RELAY_HOME 时只往那个目录写文件，不动这台电脑真正的用户环境。

$ErrorActionPreference = 'Stop'
$ProgressPreference = 'SilentlyContinue'

$script:ClaudeInstallUrl = 'https://claude.ai/install.ps1'
$script:CodexInstallUrl = 'https://chatgpt.com/codex/install.ps1'
$script:ProviderId = 'jieshangai'
$script:CodexEnvName = 'JIESHANGAI_CODEX_KEY'
$script:DefaultCodexModel = 'gpt-5.6-sol'
$script:MarkerStart = '# jieshangai-provider-start'
$script:MarkerEnd = '# jieshangai-provider-end'
$script:ModelTag = '# jieshangai-model'
$script:CatalogTag = '# jieshangai-catalog'
$script:ManifestHeader = '# jieshangai backup manifest v1'
$script:ClaudeOriginPrefix = '# jieshangai Claude origin: '

$script:ReportToken = ''
$script:ReportOrigin = ''
$script:RelayPositional = @()
$script:CodexWrites = $null
if ($PSCommandPath -and $args.Count -gt 0) {
  $script:RelayPositional = @($args)
}

function Say([string]$Message) {
  Write-Host $Message
}

function Get-ConfRoot {
  if (-not [string]::IsNullOrWhiteSpace($env:RELAY_HOME)) {
    return $env:RELAY_HOME
  }
  if (-not [string]::IsNullOrWhiteSpace($env:USERPROFILE)) {
    return $env:USERPROFILE
  }
  return $HOME
}

function Test-TrialHome {
  return -not [string]::IsNullOrWhiteSpace($env:RELAY_HOME)
}

function Write-EngineCode([string]$Code) {
  # The desktop reads a fixed ASCII marker from this invocation only. A
  # previous install-error.log may be stale, locked, or absent.
  if ($env:RELAY_ENGINE -eq '1') { Write-Host ('JAI_INSTALL ' + $Code) }
  try {
    $root = [IO.Path]::GetFullPath((Get-ConfRoot))
    Assert-ContainedFile $root '.jieshangai/install-error.log'
    Write-Utf8File (Join-Path (Join-Path $root '.jieshangai') 'install-error.log') ($Code + "`n")
  } catch { }
  Send-RelayProgress -Status 'failed' -ErrorCode $Code
}

function Test-ClaimMode {
  return $env:RELAY_CLAIM -eq '1'
}

# Best effort; never fails the install.
function Send-RelayProgress([int]$Beat = -1, [string]$Status = 'running', [string]$ErrorCode = '') {
  if (-not (Test-ClaimMode)) { return }
  if ([string]::IsNullOrWhiteSpace($script:ReportToken) -or [string]::IsNullOrWhiteSpace($script:ReportOrigin)) { return }
  $body = @{ token = $script:ReportToken; status = $Status; error = $ErrorCode }
  if ($Beat -ge 0) { $body.beat = $Beat }
  try {
    Invoke-RestMethod -Method Post -Uri ($script:ReportOrigin + '/api/install/progress') `
      -ContentType 'application/json' -Body ($body | ConvertTo-Json -Compress) -TimeoutSec 10 -UseBasicParsing | Out-Null
  } catch { }
}

function Get-RelayClaim([string]$Origin, [string]$Token) {
  try {
    $resp = Invoke-RestMethod -Method Post -Uri ($Origin + '/api/install/claim') `
      -ContentType 'application/json' -Body (@{ token = $Token } | ConvertTo-Json -Compress) -TimeoutSec 20 -UseBasicParsing
    $key = [string]$resp.data.key
    if ($key -match '^[A-Za-z0-9_-]+$') { return $key }
  } catch { }
  return $null
}

function Test-RelayConnection([string]$Origin, [string]$Secret) {
  try {
    Invoke-RestMethod -Method Get -Uri ($Origin + '/v1/models') `
      -Headers @{ Authorization = ('Bearer ' + $Secret) } -TimeoutSec 20 -UseBasicParsing | Out-Null
    return $true
  } catch {
    return $false
  }
}

function Get-CleanModelId($Value) {
  $s = [string]$Value
  if ([string]::IsNullOrWhiteSpace($s)) { return '' }
  $s = $s.Trim()
  if ($s -match '^[A-Za-z0-9._:/-]+$') { return $s }
  return ''
}

# Best-effort live catalog fetch in claim mode; never fails the install.
function Get-RelayInstallCatalog([string]$Origin, [string]$Secret, [string]$Agent, [string]$Root) {
  $out = @{
    Status       = ''
    ClaudePrimary = ''
    ClaudeSonnet = ''
    ClaudeOpus   = ''
    ClaudeHaiku  = ''
    CodexModel   = ''
    CodexPath    = ''
    CodexJson    = ''
  }
  if (-not (Test-ClaimMode)) { return $out }
  try {
    $resp = Invoke-RestMethod -Method Get -Uri ($Origin + '/api/install/catalog') `
      -Headers @{ Authorization = ('Bearer ' + $Secret) } -TimeoutSec 10 -UseBasicParsing
    if (-not $resp -or -not $resp.success -or -not $resp.data) { return $out }
    $data = $resp.data
    $models = @($data.models)
    if (-not $data.enabled -or $models.Count -eq 0) {
      $out.Status = 'withdrawn'
      return $out
    }
    $out.Status = 'ok'
    if ($Agent -eq 'claude') {
      $slots = $data.claude_slots
      $primary = Get-CleanModelId $data.default_model
      if (-not $primary -and $slots) { $primary = Get-CleanModelId $slots.primary }
      if (-not $primary) {
        foreach ($item in $models) {
          $primary = Get-CleanModelId $item.id
          if ($primary) { break }
        }
      }
      $sonnet = if ($slots) { Get-CleanModelId $slots.sonnet } else { '' }
      if (-not $sonnet) { $sonnet = $primary }
      $opus = if ($slots) { Get-CleanModelId $slots.opus } else { '' }
      if (-not $opus) { $opus = if ($sonnet) { $sonnet } else { $primary } }
      $haiku = if ($slots) { Get-CleanModelId $slots.haiku } else { '' }
      if (-not $haiku) { $haiku = if ($sonnet) { $sonnet } else { $primary } }
      if ($primary -and (-not $primary.ToLowerInvariant().StartsWith('claude'))) {
        $sonnet = $opus = $haiku = $primary
      }
      # The aliases apply to named selections. Claude Code also needs the startup model.
      $out.ClaudePrimary = $primary
      $out.ClaudeSonnet = $sonnet
      $out.ClaudeOpus = $opus
      $out.ClaudeHaiku = $haiku
    } elseif ($Agent -eq 'codex') {
      $out.CodexModel = Get-CleanModelId $data.default_model
      $defaultLevels = @(
        @{ effort = 'low'; description = 'Faster responses with lighter reasoning' }
        @{ effort = 'medium'; description = 'Balanced speed and reasoning depth' }
        @{ effort = 'high'; description = 'Greater reasoning depth for complex tasks' }
      )
      $entries = New-Object System.Collections.Generic.List[object]
      $idx = 0
      foreach ($item in $models) {
        $mid = Get-CleanModelId $item.id
        if (-not $mid) { continue }
        $name = [string]$item.display_name
        if ([string]::IsNullOrWhiteSpace($name)) { $name = $mid } else { $name = $name.Trim() }
        $ctx = 200000
        if ($item.context_window -and [int]$item.context_window -gt 0) { $ctx = [int]$item.context_window }
        $vis = ([string]$item.visibility).Trim().ToLowerInvariant()
        if ($vis -ne 'hide') { $vis = 'list' }
        $entry = [ordered]@{
          slug                         = $mid
          display_name                 = $name
          default_reasoning_level      = 'medium'
          supported_reasoning_levels   = $defaultLevels
          shell_type                   = 'shell_command'
          visibility                   = $vis
          supported_in_api             = $true
          priority                     = $idx
          base_instructions            = ''
          supports_reasoning_summaries = $true
          support_verbosity            = $false
          truncation_policy            = @{ mode = 'tokens'; limit = 10000 }
          supports_parallel_tool_calls = $true
          context_window               = $ctx
          experimental_supported_tools = @()
        }
        $vendor = [string]$item.vendor
        if (-not [string]::IsNullOrWhiteSpace($vendor)) {
          $entry['description'] = $vendor.Trim() + ' via 接上AI'
        }
        $entries.Add($entry) | Out-Null
        $idx++
      }
      if ($entries.Count -gt 0 -and -not [string]::IsNullOrWhiteSpace($Root)) {
        $catPath = Join-Path (Join-Path $Root '.jieshangai') 'codex-catalog.json'
        $payload = @{ models = $entries.ToArray() }
        $json = ConvertTo-Json -InputObject $payload -Depth 10
        $null = ConvertFrom-Json -InputObject $json
        $out.CodexJson = $json
        $out.CodexPath = $catPath
      }
    }
  } catch { }
  return $out
}

function Clear-EngineCode {
  $path = Join-Path (Join-Path (Get-ConfRoot) '.jieshangai') 'install-error.log'
  if (Test-Path -LiteralPath $path) {
    Remove-Item -LiteralPath $path -Force
  }
}

function ConvertFrom-RelayQuery([string]$Query) {
  $map = @{}
  if ([string]::IsNullOrWhiteSpace($Query)) { return $map }
  $q = $Query.Trim().TrimStart('?')
  $hash = $q.IndexOf('#')
  if ($hash -ge 0) { $q = $q.Substring(0, $hash) }
  foreach ($part in ($q -split '&')) {
    if ([string]::IsNullOrEmpty($part)) { continue }
    $i = $part.IndexOf('=')
    if ($i -lt 0) {
      $k = $part
      $v = ''
    } else {
      $k = $part.Substring(0, $i)
      $v = $part.Substring($i + 1)
    }
    $k = [Uri]::UnescapeDataString($k.Replace('+', ' ')).ToLowerInvariant()
    $v = [Uri]::UnescapeDataString($v.Replace('+', ' '))
    $map[$k] = $v
  }
  return $map
}

function Get-PathToken([string]$Raw) {
  if ($Raw -notmatch '^[a-zA-Z][a-zA-Z0-9+.-]*://') { return '' }
  $noHash = $Raw.Split('#')[0]
  $noQuery = $noHash.Split('?')[0]
  if ($noQuery -match '/i/([^/]+)/?$') {
    return [Uri]::UnescapeDataString($Matches[1])
  }
  return ''
}

function Get-QueryFromRaw([string]$Raw) {
  if ([string]::IsNullOrWhiteSpace($Raw)) { return '' }
  if ($Raw -match '^[a-zA-Z][a-zA-Z0-9+.-]*://') {
    $noHash = $Raw.Split('#')[0]
    $i = $noHash.IndexOf('?')
    if ($i -lt 0) { return '' }
    return $noHash.Substring($i + 1)
  }
  if ($Raw.Contains('=')) { return $Raw }
  return ''
}

function Resolve-RelayInput {
  $agent = ''
  $token = ''
  if (-not [string]::IsNullOrWhiteSpace($env:RELAY_AGENT)) {
    $agent = $env:RELAY_AGENT.Trim().ToLowerInvariant()
  }
  if (-not [string]::IsNullOrWhiteSpace($env:RELAY_TOKEN)) {
    $token = $env:RELAY_TOKEN.Trim()
  }
  $sources = New-Object System.Collections.Generic.List[string]
  if ($script:RelayPositional.Count -gt 0 -and -not [string]::IsNullOrWhiteSpace([string]$script:RelayPositional[0])) {
    $sources.Add([string]$script:RelayPositional[0])
  }
  foreach ($name in @('RELAY_INSTALL_URL', 'RELAY_QUERY', 'QUERY_STRING')) {
    $value = [Environment]::GetEnvironmentVariable($name)
    if (-not [string]::IsNullOrWhiteSpace($value)) { $sources.Add($value.Trim()) }
  }
  foreach ($raw in $sources) {
    $q = ConvertFrom-RelayQuery (Get-QueryFromRaw $raw)
    if ([string]::IsNullOrWhiteSpace($agent) -and $q.ContainsKey('agent')) {
      $agent = ([string]$q['agent']).Trim().ToLowerInvariant()
    }
    if ([string]::IsNullOrWhiteSpace($token)) {
      if ($q.ContainsKey('token') -and -not [string]::IsNullOrWhiteSpace([string]$q['token'])) {
        $token = ([string]$q['token']).Trim()
      } else {
        $pathToken = Get-PathToken $raw
        if (-not [string]::IsNullOrWhiteSpace($pathToken)) { $token = $pathToken.Trim() }
      }
    }
  }
  $script:RelayAgent = $agent
  $script:RelayToken = $token
}

function Test-RelayToken([string]$Value) {
  if ([string]::IsNullOrWhiteSpace($Value)) { return $false }
  if ($Value.Length -gt 200) { return $false }
  return $Value -match '^[A-Za-z0-9._~+/=-]+$'
}

function Test-SkipCli {
  $v = $env:RELAY_SKIP_CLI
  if ([string]::IsNullOrWhiteSpace($v)) { return $false }
  return @('1', 'true', 'yes', 'y') -contains $v.Trim().ToLowerInvariant()
}

function Get-SiteRoot {
  $origin = $env:RELAY_SITE_ORIGIN
  if ([string]::IsNullOrWhiteSpace($origin)) { $origin = 'https://jieshangai.com' }
  $origin = $origin.Trim().TrimEnd('/')
  # An HTTP desktop test build opts in only to its exact built-in origin.
  # Other HTTP origins still require loopback.
  $testOrigin = ($origin.StartsWith('http://') -and $origin -ceq $env:RELAY_TEST_ORIGIN)
  if (-not $testOrigin -and $origin -notmatch '^(https://|http://(127\.0\.0\.1|localhost|\[::1\])(:|/|$))') { return $null }
  if ($origin -match '[\s''"\\@]') { return $null }
  if ($origin.EndsWith('/v1')) { $origin = $origin.Substring(0, $origin.Length - 3) }
  return $origin
}

# --- backup manifest (same format/logic as client/core/backup.go and install.sh) ---
# ~/.jieshangai/backup-manifest.tsv: header, then ordinal-sorted
# <relpath with />`t<had_original 0|1>`t<sha256 of .bak|->`t<sha256 of our last write|->
function Get-ManifestPath { return (Join-Path (Join-Path (Get-ConfRoot) '.jieshangai') 'backup-manifest.tsv') }

function Get-FileSha([string]$Path) {
  return (Get-FileHash -LiteralPath $Path -Algorithm SHA256).Hash.ToLowerInvariant()
}

$script:ManagedKeys = @('.bashrc', '.claude/settings.json', '.codex/config.toml', '.zshrc')
function Assert-ContainedFile([string]$Root, [string]$Rel) {
  $parts = $Rel.Split('/')
  $path = $Root
  for ($i = 0; $i -lt $parts.Count; $i++) {
    $path = Join-Path $path $parts[$i]
    try {
      $attr = [IO.File]::GetAttributes($path)
    } catch [IO.FileNotFoundException] {
      return
    } catch [IO.DirectoryNotFoundException] {
      return
    }
    $directory = ($attr -band [IO.FileAttributes]::Directory) -ne 0
    if (($attr -band [IO.FileAttributes]::ReparsePoint) -ne 0 -or $directory -ne ($i -lt $parts.Count - 1)) {
      throw 'config-unreadable'
    }
  }
}

function Resolve-ManagedPath([string]$Root, [string]$Key) {
  $key = $Key.Replace('\', '/')
  if ($key.Split('/') -contains '..') { throw 'config-unreadable' }
  $fullRoot = [IO.Path]::GetFullPath($Root).TrimEnd('\', '/')
  $sep = [IO.Path]::DirectorySeparatorChar
  $comparison = if ($sep -eq '\') { [StringComparison]::OrdinalIgnoreCase } else { [StringComparison]::Ordinal }
  if ([IO.Path]::IsPathRooted($key)) {
    $full = [IO.Path]::GetFullPath($key)
    if (-not $full.StartsWith($fullRoot + $sep, $comparison)) { throw 'config-unreadable' }
    $key = $full.Substring($fullRoot.Length + 1).Replace('\', '/')
  }
  foreach ($allowed in $script:ManagedKeys) {
    if ([string]::Equals($key, $allowed, $comparison)) {
      return $allowed
    }
  }
  throw 'config-unreadable'
}

function Assert-InstallPaths([string]$Root, [string]$Agent) {
  $key = switch ($Agent) {
    claude { '.claude/settings.json' }
    codex { '.codex/config.toml' }
  }
  if ($key) {
    Assert-ContainedFile $Root $key
    Assert-ContainedFile $Root ($key + '.jieshangai.bak')
  }
  $shared = @('backup-manifest.tsv', 'install-stamp.json', 'install-error.log')
  if ($Agent -eq 'codex') { $shared += 'codex.env' }
  foreach ($name in $shared) {
    Assert-ContainedFile $Root ('.jieshangai/' + $name)
  }
}

function Read-Manifest([string]$Root) {
  $map = @{}
  $m = Join-Path (Join-Path $Root '.jieshangai') 'backup-manifest.tsv'
  Assert-ContainedFile $Root '.jieshangai/backup-manifest.tsv'
  if (Test-Path -LiteralPath $m -PathType Leaf) {
    foreach ($line in [IO.File]::ReadAllLines($m)) {
      if ($line -eq '' -or $line.StartsWith('#')) { continue }
      $f = $line.Split([char]9)
      if ($f.Count -ne 4 -or $f[1] -notmatch '^[01]$' -or
          $f[2] -notmatch '^(?:-|[a-f0-9]{64})$' -or $f[3] -notmatch '^(?:-|[a-f0-9]{64})$') {
        throw 'config-unreadable'
      }
      $f[0] = Resolve-ManagedPath $Root $f[0]
      if ($map.ContainsKey($f[0])) { throw 'config-unreadable' }
      $map[$f[0]] = $f
    }
  }
  return $map
}

function Publish-TempFile([string]$Temp, [string]$Path) {
  # Keep the previous file only until the Windows user key is verified.
  # File.Replace keeps the original metadata, including its permissions.
  $exists = [IO.File]::Exists($Path)
  $backup = $null
  if ($null -ne $script:CodexWrites) {
    $hash = Get-FileSha $Temp
    if ($exists) { $backup = $Temp + '.previous' }
  }
  if ($backup) {
    try { [IO.File]::Replace($Temp, $Path, $backup) } catch {
      if ([IO.File]::Exists($backup) -and -not [IO.File]::Exists($Path)) {
        [IO.File]::Move($backup, $Path)
      }
      throw
    }
  } elseif ($exists) {
    [IO.File]::Replace($Temp, $Path, [NullString]::Value)
  } else {
    [IO.File]::Move($Temp, $Path)
  }
  if ($null -ne $script:CodexWrites) {
    $script:CodexWrites.Add(@{Path=$Path; Backup=$backup; Hash=$hash})
  }
}

function Complete-CodexWrites([bool]$Commit) {
  $writes = $script:CodexWrites
  $script:CodexWrites = $null
  $failed = $false
  # The manifest can be published more than once. Undo in reverse order
  # and never overwrite a concurrent edit or a replacement link.
  for ($i = $writes.Count - 1; $i -ge 0; $i--) {
    $item = $writes[$i]
    try {
      if ($Commit) {
        if ($item.Backup) { [IO.File]::Delete($item.Backup) }
        continue
      }
      $root = [IO.Path]::GetFullPath((Get-ConfRoot)).TrimEnd('\','/')
      Assert-ContainedFile $root ($item.Path.Substring($root.Length + 1).Replace('\','/'))
      if ((Get-FileSha $item.Path) -ne $item.Hash) { throw 'config-changed' }
      if ($item.Backup) {
        [IO.File]::Replace($item.Backup, $item.Path, [NullString]::Value)
      } else {
        [IO.File]::Delete($item.Path)
      }
    } catch { $failed = $true }
  }
  if ($failed -and -not $Commit) { throw 'config-rollback-failed' }
}

function Copy-AtomicFile([string]$Source, [string]$Path, [string]$Expected = '') {
  $dir = Split-Path -Parent $Path
  [void][IO.Directory]::CreateDirectory($dir)
  $tmp = Join-Path $dir ('.jieshangai.' + [Guid]::NewGuid().ToString('N'))
  try {
    [IO.File]::Copy($Source, $tmp)
    if ($Expected -and (Get-FileSha $tmp) -ne $Expected) { throw 'config-unreadable' }
    Publish-TempFile $tmp $Path
  } finally {
    if ([IO.File]::Exists($tmp)) { [IO.File]::Delete($tmp) }
  }
}

function Write-Utf8File([string]$Path, [string]$Text, [switch]$Private) {
  $dir = Split-Path -Parent $Path
  [void][IO.Directory]::CreateDirectory($dir)
  $tmp = Join-Path $dir ('.jieshangai.' + [Guid]::NewGuid().ToString('N'))
  if ($Private -and [IO.Path]::DirectorySeparatorChar -eq '/') {
    $tmp = & mktemp (Join-Path $dir '.jieshangai.XXXXXX')
    if ($LASTEXITCODE -ne 0) { throw 'config-write-failed' }
  }
  $utf8 = New-Object System.Text.UTF8Encoding $false
  try {
    [IO.File]::WriteAllText($tmp, $Text, $utf8)
    Publish-TempFile $tmp $Path
  } finally {
    if ([IO.File]::Exists($tmp)) { [IO.File]::Delete($tmp) }
  }
}

function Save-Manifest($Map, [string]$ClaudeOrigin) {
  $m = Get-ManifestPath
  if ($Map.Count -eq 0) {
    if (Test-Path -LiteralPath $m) { Remove-Item -LiteralPath $m -Force }
    return
  }
  $keys = [string[]]@($Map.Keys)
  [Array]::Sort($keys, [StringComparer]::Ordinal)
  $sb = New-Object System.Text.StringBuilder
  [void]$sb.Append($script:ManifestHeader + "`n")
  if ($ClaudeOrigin) {
    [void]$sb.Append($script:ClaudeOriginPrefix + $ClaudeOrigin + "`n")
  } elseif (Test-Path -LiteralPath $m -PathType Leaf) {
    # Close the reader before replacing or deleting the manifest on Windows.
    foreach ($line in [IO.File]::ReadAllLines($m)) {
      if ($line.StartsWith($script:ClaudeOriginPrefix, [StringComparison]::Ordinal)) {
        [void]$sb.Append($line + "`n")
        break
      }
    }
  }
  foreach ($k in $keys) { [void]$sb.Append((($Map[$k]) -join "`t") + "`n") }
  Write-Utf8File $m $sb.ToString() -Private
}

function Backup-Once([string]$Path) {
  $root = Get-ConfRoot
  $map = Read-Manifest $root
  $key = Resolve-ManagedPath $root $Path
  if ($map.ContainsKey($key)) { return }
  $bak = $Path + '.jieshangai.bak'
  $had = '0'; $orig = '-'
  if (Test-Path -LiteralPath $bak -PathType Leaf) {
    $had = '1'; $orig = Get-FileSha $bak
  } elseif (Test-Path -LiteralPath $Path -PathType Leaf) {
    Copy-AtomicFile $Path $bak
    $had = '1'; $orig = Get-FileSha $bak
  }
  $map[$key] = @($key, $had, $orig, '-')
  Save-Manifest $map
}

function Write-RecordedWrite([string]$Path, [string]$ClaudeOrigin, [string]$Previous) {
  $root = Get-ConfRoot
  $map = Read-Manifest $root
  $key = Resolve-ManagedPath $root $Path
  if (-not $map.ContainsKey($key)) { return }
  $e = $map[$key]
  # Preserve the clean fingerprint even when the Claude origin changes.
  if ($Previous -and $e[3] -ne '-' -and $Previous -ne $e[3] -and $Previous -ne $e[2]) {
    if ($ClaudeOrigin) { Save-Manifest $map $ClaudeOrigin }
    return
  }
  $map[$key] = @($key, $e[1], $e[2], (Get-FileSha $Path))
  Save-Manifest $map $ClaudeOrigin
}

function Set-NoteProperty($Object, [string]$Name, $Value) {
  if ($Object.PSObject.Properties[$Name]) {
    $Object.$Name = $Value
  } else {
    $Object | Add-Member -NotePropertyName $Name -NotePropertyValue $Value
  }
}

function Write-ClaudeSettings([string]$Path, [string]$Base, [string]$Secret, [hashtable]$Catalog = $null) {
  $dir = Split-Path -Parent $Path
  if (-not (Test-Path -LiteralPath $dir)) {
    New-Item -ItemType Directory -Path $dir -Force | Out-Null
  }
  $data = New-Object PSObject
  $previous = ''
  if (Test-Path -LiteralPath $Path) {
    $previous = Get-FileSha $Path
    $raw = [IO.File]::ReadAllText($Path)
    if (-not [string]::IsNullOrWhiteSpace($raw)) {
      $parsed = $raw | ConvertFrom-Json
      if ($parsed -is [System.Array] -or $null -eq $parsed) {
        throw 'config-write-failed'
      }
      $data = $parsed
    }
  }
  if (-not $data.PSObject.Properties['env'] -or $null -eq $data.env -or $data.env -is [System.Array]) {
    Set-NoteProperty $data 'env' (New-Object PSObject)
  }
  Set-NoteProperty $data.env 'ANTHROPIC_BASE_URL' $Base
  Set-NoteProperty $data.env 'ANTHROPIC_AUTH_TOKEN' $Secret
  if ($null -ne $data.env.PSObject.Properties['ANTHROPIC_API_KEY']) {
    $data.env.PSObject.Properties.Remove('ANTHROPIC_API_KEY')
  }
  Set-NoteProperty $data.env 'CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC' '1'
  Set-NoteProperty $data.env 'DISABLE_TELEMETRY' '1'
  Set-NoteProperty $data.env 'DISABLE_ERROR_REPORTING' '1'
  if ($null -ne $Catalog) {
    if ([string]$Catalog.Status -eq 'withdrawn') {
      foreach ($k in @('ANTHROPIC_MODEL', 'ANTHROPIC_DEFAULT_SONNET_MODEL', 'ANTHROPIC_DEFAULT_OPUS_MODEL', 'ANTHROPIC_DEFAULT_HAIKU_MODEL')) {
        if ($null -ne $data.env.PSObject.Properties[$k]) {
          $data.env.PSObject.Properties.Remove($k)
        }
      }
    } elseif ($Catalog.ClaudePrimary) {
      Set-NoteProperty $data.env 'ANTHROPIC_MODEL' ([string]$Catalog.ClaudePrimary)
      $mSonnet = [string]$Catalog.ClaudeSonnet
      $mOpus = [string]$Catalog.ClaudeOpus
      $mHaiku = [string]$Catalog.ClaudeHaiku
      if ($mSonnet) { Set-NoteProperty $data.env 'ANTHROPIC_DEFAULT_SONNET_MODEL' $mSonnet }
      if ($mOpus) { Set-NoteProperty $data.env 'ANTHROPIC_DEFAULT_OPUS_MODEL' $mOpus }
      if ($mHaiku) { Set-NoteProperty $data.env 'ANTHROPIC_DEFAULT_HAIKU_MODEL' $mHaiku }
    }
  }
  $json = ConvertTo-Json -InputObject $data -Depth 100
  $null = ConvertFrom-Json -InputObject $json
  Backup-Once $Path
  Write-Utf8File $Path ($json.TrimEnd() + "`n") -Private
  Write-RecordedWrite $Path $Base $previous
}

function Test-TomlTag([string]$Comment, [string]$Tag) {
  return $Comment -ceq $Tag -or $Comment.StartsWith($Tag + ' | #', [StringComparison]::Ordinal)
}

function Format-TomlAssignment($Entry, [string]$Value, [string]$Tag = '') {
  $comment = $Entry.Comment
  if ($Tag -and (Test-TomlTag $comment $Tag)) {
    $comment = if ($comment -ceq $Tag) { '' } else { $comment.Substring($Tag.Length + 3) }
  }
  if ($Tag) {
    $Value += ' ' + $Tag
    if ($comment) { $Value += ' | ' + $comment }
  } elseif ($comment) {
    $Value += ' ' + $comment
  }
  return $Entry.Prefix + $Value
}

function Remove-TomlAssignment($Entry, [string]$Tag = '') {
  $comment = $Entry.Comment
  if ($Tag) {
    $comment = if ($comment -ceq $Tag) { '' } else { $comment.Substring($Tag.Length + 3) }
  }
  if ($comment) { return ($Entry.Prefix -replace '^([ \t]*).*$', '$1') + $comment }
  return $null
}

function Edit-CodexText([string]$Text, [switch]$Clear, [string]$Base, [string]$Model, [string]$CatalogPath, [bool]$ClearCatalog, [string]$QueryCatalog, [string]$ConfigPath) {
  $eol = if ($Text -match "^[^`n]*`r`n") { "`r`n" } else { "`n" }
  $dq = [string][char]34
  $sq = [string][char]39
  $quote = ''
  $depth = 0
  $inRoot = $true
  $inBlock = $false
  $blockSeen = $blockProvider = $false
  $relayEnv = $relayWire = $preserveTail = $false
  $changed = $false
  $lines = New-Object System.Collections.Generic.List[object]
  $keys = @{}
  foreach ($line in $Text.Split([char]10)) {
    $raw = $line.TrimEnd([char]13)
    $top = $quote -eq '' -and $depth -eq 0
    $marker = $raw.Trim([char[]]@(' ', "`t"))
    if ($top -and $marker -ceq $script:MarkerStart) {
      if ($blockSeen) { throw 'config-unreadable' }
      $blockSeen = $inBlock = $changed = $true
      continue
    }
    if ($top -and $inBlock -and $marker -ceq $script:MarkerEnd) {
      if (-not $blockProvider) { throw 'config-unreadable' }
      $inBlock = $false
      continue
    }
    $comment = ''
    $valueEnd = $raw.Length
    for ($i = 0; $i -lt $raw.Length; $i++) {
      $c = [string]$raw[$i]
      if ($quote) {
        if ($c -eq '\' -and $quote.StartsWith($dq)) { $i++; continue }
        if ($raw.IndexOf($quote, $i, [StringComparison]::Ordinal) -eq $i) {
          $i += $quote.Length - 1
          $quote = ''
        }
      } elseif ($c -eq '#') {
        $comment = $raw.Substring($i).TrimEnd()
        $valueEnd = $i
        break
      } elseif ($c -eq $dq -or $c -eq $sq) {
        $quote = $c
        if ($raw.IndexOf(($c * 3), $i, [StringComparison]::Ordinal) -eq $i) {
          $quote = $c * 3
          $i += 2
        }
      } elseif ($c -eq '[' -or $c -eq '{') {
        $depth++
      } elseif ($c -eq ']' -or $c -eq '}') {
        $depth--
        if ($depth -lt 0) { throw 'config-unreadable' }
      }
    }
    if ($quote.Length -eq 1) { throw 'config-unreadable' }
    if ($top) {
      $statement = $raw.Substring(0, $valueEnd)
      if ($statement -match '^[ \t]*\[') {
        $inRoot = $false
        if ($depth -or $quote -or $statement -notmatch '\][ \t]*$') { throw 'config-unreadable' }
        if ($inBlock) {
          $isProvider = $statement -cmatch '^[ \t]*\[[ \t]*(?:model_providers|"model_providers"|''model_providers'')[ \t]*\.[ \t]*(?:jieshangai|"jieshangai"|''jieshangai'')[ \t]*\][ \t]*$'
          if (-not $blockProvider) {
            if (-not $isProvider) { throw 'config-unreadable' }
            $blockProvider = $true
          } else {
            # Codex can insert user tables before the trailing end marker.
            if ($isProvider -or -not ($relayEnv -and $relayWire)) { throw 'config-unreadable' }
            $preserveTail = $true
          }
        }
      } elseif ($statement -notmatch '^[ \t]*$' -and (($inBlock -and -not $blockProvider) -or $statement -notmatch '=[ \t]*[^ \t]')) {
        throw 'config-unreadable'
      }
    }
    if ($inBlock -and -not $preserveTail) {
      if ($top -and $blockProvider) {
        if ($relayEnv -and $relayWire -and -not $statement.Trim()) { $lines.Add($raw) }
        if ($statement -cmatch '^[ \t]*env_key[ \t]*=[ \t]*"JIESHANGAI_CODEX_KEY"[ \t]*$') { $relayEnv = $true }
        if ($statement -cmatch '^[ \t]*wire_api[ \t]*=[ \t]*"responses"[ \t]*$') { $relayWire = $true }
      }
      continue
    }
    if ($top -and $inRoot) {
      $m = [regex]::Match($raw, '^[ \t]*(?<key>[a-z_]+|"[a-z_]+"|''[a-z_]+'')[ \t]*=[ \t]*')
      if ($m.Success) {
        $key = $m.Groups['key'].Value.Trim([char[]]@([char]34, [char]39))
        if ($key -cin @('model_provider', 'model', 'model_catalog_json')) {
          if ($keys.ContainsKey($key) -or $depth -or $quote) { throw 'config-unreadable' }
          $value = $raw.Substring($m.Length, $valueEnd - $m.Length).TrimEnd()
          if ($value -cnotmatch '^(?:"(?:[^"\\]|\\.)*"|''[^'']*'')$') { throw 'config-unreadable' }
          $keys[$key] = @{ Index = $lines.Count; Prefix = $m.Value; Value = $value; Comment = $comment }
        }
      }
    }
    $lines.Add($raw)
  }
  if ($inBlock -or $quote -or $depth) { throw 'config-unreadable' }

  $provider = $keys['model_provider']
  $modelEntry = $keys['model']
  $catalog = $keys['model_catalog_json']
  if ($QueryCatalog) {
    if (-not $catalog) { return $false }
    $literal = $catalog.Value
    $target = if ($literal.StartsWith("'")) { $literal.Substring(1, $literal.Length - 2) } else { ConvertFrom-Json -InputObject $literal }
    if (-not $target) { return $false }
    $configDir = [IO.Path]::GetDirectoryName($ConfigPath)
    if ($target -cmatch '^[~][\\/]') {
      $target = Join-Path ([IO.Path]::GetDirectoryName($configDir)) $target.Substring(2)
    } elseif (-not [IO.Path]::IsPathRooted($target)) {
      $target = Join-Path $configDir $target
    }
    $comparison = if ([IO.Path]::DirectorySeparatorChar -eq '\') { [StringComparison]::OrdinalIgnoreCase } else { [StringComparison]::Ordinal }
    return [string]::Equals([IO.Path]::GetFullPath($target), $QueryCatalog, $comparison)
  }
  $head = New-Object System.Collections.Generic.List[string]
  $extraModel = $extraCatalog = ''
  if ($Clear) {
    if ($provider -and $provider.Value -cin @('"jieshangai"', "'jieshangai'")) {
      $lines[$provider.Index] = Remove-TomlAssignment $provider
      $changed = $true
    }
    if ($modelEntry -and (Test-TomlTag $modelEntry.Comment '# jieshangai-model')) {
      $lines[$modelEntry.Index] = Remove-TomlAssignment $modelEntry '# jieshangai-model'
      $changed = $true
    }
    if ($catalog -and (Test-TomlTag $catalog.Comment '# jieshangai-catalog')) {
      $lines[$catalog.Index] = Remove-TomlAssignment $catalog '# jieshangai-catalog'
      $changed = $true
    }
    if (-not $changed) { return $Text }
  } else {
    if ($provider) {
      $lines[$provider.Index] = Format-TomlAssignment $provider '"jieshangai"'
    } else {
      $head.Add('model_provider = "jieshangai"')
    }
    if (-not $modelEntry -and -not $Model) { $Model = $script:DefaultCodexModel }
    if ($Model) {
      $literal = '"' + $Model + '"'
      if ($modelEntry) {
        $lines[$modelEntry.Index] = Format-TomlAssignment $modelEntry $literal '# jieshangai-model'
      } elseif ($provider) {
        $extraModel = 'model = ' + $literal + ' # jieshangai-model'
      } else {
        $head.Add('model = ' + $literal + ' # jieshangai-model')
      }
    }
    if ($CatalogPath) {
      $literal = ConvertTo-Json -InputObject $CatalogPath -Compress
      if ($catalog) {
        $lines[$catalog.Index] = Format-TomlAssignment $catalog $literal '# jieshangai-catalog'
      } elseif ($provider -or $modelEntry) {
        $extraCatalog = 'model_catalog_json = ' + $literal + ' # jieshangai-catalog'
      } else {
        $head.Add('model_catalog_json = ' + $literal + ' # jieshangai-catalog')
      }
    } elseif ($ClearCatalog -and $catalog -and (Test-TomlTag $catalog.Comment '# jieshangai-catalog')) {
      $lines[$catalog.Index] = Remove-TomlAssignment $catalog '# jieshangai-catalog'
    }
  }
  $catalogIndex = [Math]::Max($(if ($provider) { $provider.Index } else { -1 }), $(if ($modelEntry) { $modelEntry.Index } else { -1 }))
  for ($i = 0; $i -lt $lines.Count; $i++) {
    if ($null -ne $lines[$i]) { $head.Add($lines[$i]) }
    if ($extraModel -and $i -eq $provider.Index) { $head.Add($extraModel) }
    if ($extraCatalog -and $i -eq $catalogIndex) { $head.Add($extraCatalog) }
  }
  while ($head.Count -gt 0 -and $head[$head.Count - 1] -eq '') { $head.RemoveAt($head.Count - 1) }
  if (-not $Clear) {
    $head.Add('')
    $head.Add($script:MarkerStart)
    $head.Add('[model_providers.jieshangai]')
    $head.Add('name = "接上AI"')
    $head.Add('base_url = "' + $Base + '"')
    $head.Add('env_key = "JIESHANGAI_CODEX_KEY"')
    $head.Add('wire_api = "responses"')
    $head.Add($script:MarkerEnd)
  }
  return ($head -join $eol) + $eol
}

function Remove-UnusedCatalog([string]$Root) {
  $catalog = Join-Path (Join-Path $Root '.jieshangai') 'codex-catalog.json'
  if (-not (Test-Path -LiteralPath $catalog -PathType Leaf)) { return }
  $codex = Join-Path $Root '.codex/config.toml'
  if (Test-Path -LiteralPath $codex -PathType Leaf) {
    $text = [IO.File]::ReadAllText($codex)
    try {
      if (Edit-CodexText $text -QueryCatalog $catalog -ConfigPath $codex) { return }
    } catch { return }
  }
  [IO.File]::Delete($catalog)
}

function Write-CodexConfig([string]$Path, [string]$Base, [string]$Model, [string]$CatalogPath = '', [string]$CatalogJson = '', [bool]$ClearCatalog = $false) {
  $previous = if ([IO.File]::Exists($Path)) { Get-FileSha $Path } else { '-' }
  $text = if (Test-Path -LiteralPath $Path) { [IO.File]::ReadAllText($Path) } else { '' }
  $out = Edit-CodexText $text -Base $Base -Model $Model -CatalogPath $CatalogPath -ClearCatalog $ClearCatalog
  # Re-scan rendered output before publishing either artifact.
  $null = Edit-CodexText $out -Clear
  Backup-Once $Path
  if ($CatalogPath) {
    $catalog = ConvertFrom-Json -InputObject $CatalogJson
    if (@($catalog.models).Count -eq 0 -or -not $catalog.models[0].slug) { throw 'config-write-failed' }
    Write-Utf8File $CatalogPath ($CatalogJson.TrimEnd() + "`n")
  }
  Write-Utf8File $Path $out
  Write-RecordedWrite $Path -Previous $previous
}

function Write-CodexEnvFile([string]$Path, [string]$Secret) {
  $escaped = $Secret.Replace("'", "'\''")
  $line = 'export ' + $script:CodexEnvName + "='" + $escaped + "'"
  Write-Utf8File $Path ($line + "`n") -Private
}

function Set-CodexProcessEnv([string]$Secret) {
  if (Test-TrialHome) { return }
  $name = $script:CodexEnvName
  $attempted = $false
  try {
    $old = [Environment]::GetEnvironmentVariable($name, 'User')
    if ($old -cne $Secret) {
      $attempted = $true
      [Environment]::SetEnvironmentVariable($name, $Secret, 'User')
      if ([Environment]::GetEnvironmentVariable($name, 'User') -cne $Secret) { throw 'user-env-failed' }
    }
    Set-Item -Path ('Env:' + $name) -Value $Secret
  } catch {
    # A failure can also happen after the registry write. Do not roll
    # another process's newer credential back to ours.
    if ($attempted) {
      try {
        if ([Environment]::GetEnvironmentVariable($name, 'User') -ceq $Secret) {
          [Environment]::SetEnvironmentVariable($name, $old, 'User')
          if ([Environment]::GetEnvironmentVariable($name, 'User') -cne $old) { throw 'config-rollback-failed' }
        }
      } catch { throw 'config-rollback-failed' }
    }
    throw 'user-env-failed'
  }
}

function Write-Stamp([string]$Assistant, [string]$Cli) {
  $dir = Join-Path (Get-ConfRoot) '.jieshangai'
  if (-not (Test-Path -LiteralPath $dir)) {
    New-Item -ItemType Directory -Path $dir -Force | Out-Null
  }
  $path = Join-Path $dir 'install-stamp.json'
  $json = '{"assistant":"' + $Assistant + '","cli":"' + $Cli + '","connection":"ok"}' + "`n"
  Write-Utf8File $path $json
}

function Update-ToolPath {
  $dirs = @()
  if (-not [string]::IsNullOrWhiteSpace($env:USERPROFILE)) {
    $dirs += (Join-Path $env:USERPROFILE '.local\bin')
  }
  if (-not [string]::IsNullOrWhiteSpace($env:LOCALAPPDATA)) {
    $dirs += (Join-Path $env:LOCALAPPDATA 'Programs\OpenAI\Codex\bin')
  }
  foreach ($dir in $dirs) {
    if ([string]::IsNullOrWhiteSpace($dir)) { continue }
    if (-not (Test-Path -LiteralPath $dir)) { continue }
    $parts = @($env:PATH -split ';')
    if ($parts -notcontains $dir) {
      $env:PATH = $dir + ';' + $env:PATH
    }
  }
}

function Ensure-PersistentToolPath([string]$Agent) {
  if (Test-TrialHome) { return }
  $dir = Join-Path (Join-Path (Get-ConfRoot) '.jieshangai') 'tools\bin'
  if (-not [IO.File]::Exists((Join-Path $dir ($Agent + '.cmd')))) { return }
  $key = $null
  try {
    # Only request write access when needed. Read again after reopening
    # so we keep changes from another installer.
    foreach ($write in $false,$true) {
      $key = [Microsoft.Win32.Registry]::CurrentUser.OpenSubKey('Environment', $write)
      if ($null -eq $key) {
        if (-not $write) { continue }
        $key = [Microsoft.Win32.Registry]::CurrentUser.CreateSubKey('Environment')
      }
      $raw = $key.GetValue('Path', $null, [Microsoft.Win32.RegistryValueOptions]::DoNotExpandEnvironmentNames)
      if ($null -ne $raw -and $raw -isnot [string]) { return }
      if (@($raw -split ';' | Where-Object { $_.Trim().TrimEnd('\','/') -ieq $dir }).Count) { return }
      if (-not $write) { $key.Close(); $key = $null }
    }
    $kind = if ($null -eq $raw) { [Microsoft.Win32.RegistryValueKind]::ExpandString } else { $key.GetValueKind('Path') }
    $next = if ($raw) { $raw + ';' + $dir } else { $dir }
    $key.SetValue('Path', $next, $kind)
    $type = @"
using System;
using System.Runtime.InteropServices;
public static class JieshangaiEnvBroadcast {
  [DllImport("user32.dll", CharSet=CharSet.Unicode, SetLastError=true)]
  public static extern IntPtr SendMessageTimeout(IntPtr hWnd, uint Msg, UIntPtr wParam, string lParam, uint flags, uint timeout, out UIntPtr result);
}
"@
    Add-Type -TypeDefinition $type -ErrorAction SilentlyContinue | Out-Null
    $result = [UIntPtr]::Zero
    [JieshangaiEnvBroadcast]::SendMessageTimeout([IntPtr]0xffff, 0x1a, [UIntPtr]::Zero, 'Environment', 2, 5000, [ref]$result) | Out-Null
  } catch { Write-EngineCode 'user-path-failed' } finally {
    if ($null -ne $key) { $key.Close() }
  }
}

function Test-Tool([string]$Name) {
  return [bool](Get-Command $Name -ErrorAction SilentlyContinue)
}

function Install-OfficialCli([string]$Url) {
  $tmp = Join-Path $env:TEMP ('jieshangai-install-' + [guid]::NewGuid().ToString('n') + '.ps1')
  try {
    Invoke-WebRequest -Uri $Url -OutFile $tmp -UseBasicParsing
    $env:CODEX_NON_INTERACTIVE = '1'
    $hostExe = Join-Path $env:SystemRoot 'System32\WindowsPowerShell\v1.0\powershell.exe'
    if (-not (Test-Path -LiteralPath $hostExe)) { $hostExe = 'powershell.exe' }
    & $hostExe -NoProfile -ExecutionPolicy Bypass -File $tmp | Out-Host
    if ($null -ne $LASTEXITCODE -and $LASTEXITCODE -ne 0) { return $false }
    return $true
  } catch {
    return $false
  } finally {
    if (Test-Path -LiteralPath $tmp) { Remove-Item -LiteralPath $tmp -Force }
  }
}

function Show-ClaudeNext([bool]$InstalledNow, [bool]$Found) {
  Say '好了。'
  if ($Found -and -not $InstalledNow) {
    Say '在命令窗口输入 claude ，按回车就能开始。'
  } else {
    Say '如果这个窗口提示找不到 claude，关掉再开一次，然后输入 claude ，按回车。'
  }
}

function Show-CodexNext([bool]$Found) {
  Say '好了。'
  if ($Found) {
    Say '在这个窗口输入 codex ，按回车。'
  } else {
    Say '如果这个窗口提示找不到 codex，关掉再开一次，然后输入 codex ，按回车。'
  }
  Say '如果它问要不要信任这个文件夹，选信任当前项目。'
}

function Invoke-RelayInstall {
  $root = [IO.Path]::GetFullPath((Get-ConfRoot))
  Resolve-RelayInput
  $agent = [string]$script:RelayAgent
  $token = [string]$script:RelayToken
  try {
    Assert-InstallPaths $root $agent
    $null = Read-Manifest $root
  } catch {
    Say '配置文件读不了，请稍后再试。'
    return 1
  }

  if ([string]::IsNullOrWhiteSpace($agent) -and [string]::IsNullOrWhiteSpace($token)) {
    Write-EngineCode 'missing-input'
    Say '这行命令不完整，回到网页重新复制一次。'
    return 1
  }
  if ($agent -ne 'claude' -and $agent -ne 'codex') {
    Write-EngineCode 'bad-agent'
    Say '不知道要装哪一个助手，回到网页重新复制一次命令。'
    return 1
  }
  if (-not (Test-RelayToken $token)) {
    Write-EngineCode 'missing-input'
    Say '这行命令不完整，回到网页重新复制一次。'
    return 1
  }

  $secret = $token
  if (-not [string]::IsNullOrWhiteSpace($env:RELAY_SECRET)) {
    $secret = $env:RELAY_SECRET
  }
  if ($secret.IndexOfAny([char[]]@("`n", "`r")) -ge 0) {
    Write-EngineCode 'config-write-failed'
    Say '写连接的时候出错了。回到网页看看下一步，或打开帮助页联系我们。'
    return 1
  }

  $origin = Get-SiteRoot
  if ([string]::IsNullOrWhiteSpace($origin)) {
    Write-EngineCode 'config-write-failed'
    Say '写连接的时候出错了。回到网页看看下一步，或打开帮助页联系我们。'
    return 1
  }
  $script:ReportToken = $token
  $script:ReportOrigin = $origin
  Send-RelayProgress -Beat 1
  if ((Test-ClaimMode) -and [string]::IsNullOrWhiteSpace($env:RELAY_SECRET)) {
    $claimed = Get-RelayClaim $origin $token
    if (-not $claimed) {
      Write-EngineCode 'claim-failed'
      Say '连不上服务器，请检查网络后回到网页重新复制一次命令。'
      return 1
    }
    $secret = $claimed
  }

  Send-RelayProgress -Beat 2
  $found = $false
  $installedNow = $false
  $cliState = 'present'
  if ($agent -eq 'claude') {
    Say '正在看看这台电脑上有没有 Claude Code……'
  } else {
    Say '正在看看这台电脑上有没有 Codex……'
  }
  Update-ToolPath
  if (Test-Tool $agent) {
    $found = $true
    Say '已经有了，不用再装。'
    $cliState = 'present'
  } elseif (Test-SkipCli) {
    Say '这台电脑上还没有这个助手，这次没有去官网下载。'
    $cliState = 'skipped'
  } else {
    Say '没找到，我去官网帮你装，可能要等一会儿。'
    $url = $script:ClaudeInstallUrl
    if ($agent -eq 'codex') { $url = $script:CodexInstallUrl }
    $installerOk = Install-OfficialCli $url
    Update-ToolPath
    if (Test-Tool $agent) {
      $found = $true
      $installedNow = $true
      $cliState = 'installed'
      Say '装好了。'
    } elseif ($installerOk) {
      $installedNow = $true
      $cliState = 'installed'
      Say '装好了。'
    } else {
      $cliState = 'failed'
    }
  }

  if ($cliState -ne 'failed' -and -not (Test-SkipCli)) { Ensure-PersistentToolPath $agent }

  Send-RelayProgress -Beat 3
  Say '正在把连接写好……'
  $catalog = Get-RelayInstallCatalog $origin $secret $agent $root
  try {
    Assert-InstallPaths $root $agent
    if ($agent -eq 'claude') {
      Write-ClaudeSettings (Join-Path (Join-Path $root '.claude') 'settings.json') $origin $secret $catalog
    } else {
      $model = ''
      if (-not [string]::IsNullOrWhiteSpace($env:RELAY_CODEX_MODEL)) {
        $model = $env:RELAY_CODEX_MODEL.Trim()
        if ($model -notmatch '^[A-Za-z0-9._:-]+$') {
          throw 'config-write-failed'
        }
      }
      if ([string]::IsNullOrWhiteSpace($model) -and -not [string]::IsNullOrWhiteSpace([string]$catalog.CodexModel)) {
        $model = [string]$catalog.CodexModel
      }
      if ($catalog.CodexPath -or $catalog.Status -eq 'withdrawn') {
        Assert-ContainedFile $root '.jieshangai/codex-catalog.json'
      }
      $script:CodexWrites = [Collections.Generic.List[object]]::new()
      $commit = $false
      try {
        Write-CodexConfig (Join-Path (Join-Path $root '.codex') 'config.toml') ($origin + '/v1') $model ([string]$catalog.CodexPath) ([string]$catalog.CodexJson) ([string]$catalog.Status -eq 'withdrawn')
        Write-CodexEnvFile (Join-Path (Join-Path $root '.jieshangai') 'codex.env') $secret
        Set-CodexProcessEnv $secret
        $commit = $true
      } finally { Complete-CodexWrites $commit }
      if ([string]$catalog.Status -eq 'withdrawn') {
        Remove-UnusedCatalog $root
      }
    }
  } catch {
    if ($_.Exception.Message -eq 'config-rollback-failed') {
      Write-EngineCode 'config-rollback-failed'
      Say '接入未完成，部分设置未能还原。请先核对 Codex 的账户和文件权限，暂勿重装。'
      return 1
    }
    if ($_.Exception.Message -eq 'user-env-failed') {
      Write-EngineCode 'user-env-failed'
      Say '未能保存 Windows 用户设置。请检查本机权限后再试，无需重装。'
      return 1
    }
    Write-EngineCode 'config-write-failed'
    Say '写连接的时候出错了。回到网页看看下一步，或打开帮助页联系我们。'
    return 1
  }

  if ($cliState -eq 'failed') {
    Write-EngineCode 'cli-install-failed'
    Say '连接已经写好了，但助手没装上。回到网页看看下一步，或打开帮助页联系我们。'
    return 1
  }

  if (Test-ClaimMode) {
    Send-RelayProgress -Beat 4
    Say '正在测试连接……'
    if (-not (Test-RelayConnection $origin $secret)) {
      Write-EngineCode 'connection-test-failed'
      Say '连接没测通。检查网络后回到网页重新复制一次命令，或打开帮助页联系我们。'
      return 1
    }
  }

  Write-Stamp $agent $cliState
  Clear-EngineCode
  Send-RelayProgress -Beat 5 -Status 'done'
  Say '写好了。'
  if ($cliState -eq 'skipped') {
    if ($agent -eq 'claude') {
      Say '等助手装上之后，在命令窗口输入 claude ，按回车。'
    } else {
      Say '等助手装上之后，在这个窗口输入 codex ，按回车。'
      Say '如果它问要不要信任这个文件夹，选信任当前项目。'
    }
    return 0
  }
  if ($agent -eq 'claude') {
    Show-ClaudeNext $installedNow $found
  } else {
    Show-CodexNext $found
  }
  return 0
}

$relayExit = 1
try {
  $relayExit = Invoke-RelayInstall
} catch {
  Write-EngineCode 'unexpected'
  Say '写连接的时候出错了。回到网页看看下一步，或打开帮助页联系我们。'
  $relayExit = 1
}

if ($PSCommandPath) {
  exit $relayExit
}
