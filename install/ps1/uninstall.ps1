# 接上AI · 清掉本站写进这台电脑的连接（不卸载官方 CLI）
# 有备份且指纹对得上：换回装之前的原样；否则只去掉我方条目。
# 与 client/core（Restore）、uninstall.sh 同一逻辑、同一份 backup-manifest.tsv。
# 写入后用户又改过：打印一行并要求确认（RELAY_CONFIRM=1 或在窗口输入 y）。
#
# 正式形态：irm https://jieshangai.com/u | iex
# 网关 /u 可注入 RELAY_SITE_ORIGIN。本脚本不调用撤销接口（本机通常没有登录态）。
# 设了 RELAY_HOME 时只动那个目录，不清用户环境变量。屏幕上不打印连接内容。

$ErrorActionPreference = 'Stop'
$ProgressPreference = 'SilentlyContinue'

$script:CodexEnvName = 'JIESHANGAI_CODEX_KEY'
$script:MarkerStart = '# jieshangai-provider-start'
$script:MarkerEnd = '# jieshangai-provider-end'
$script:RcStart = '# jieshangai-connection-start'
$script:RcEnd = '# jieshangai-connection-end'
$script:NoBackupMsg = '已去掉我们加的设置。如果你以前自己选过模型，需要重新选一次。'
$script:RestoredMsg = '已经恢复好了。'
$script:EditedPrompt = '你后来自己改过的地方，也会一起恢复。要恢复请输入 y 后按回车：'
$script:DeclinedMsg = '没有动任何文件。'
$script:ClaudeOriginPrefix = '# jieshangai Claude origin: '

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

$script:ManagedKeys = @('.bashrc', '.claude/settings.json', '.codex/config.toml', '.zshrc')
$script:SiteFiles = @('codex.env', 'codex-catalog.json', 'model-prefs.json', 'install-stamp.json', 'install-error.log')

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
      Assert-ContainedFile $Root $allowed
      return $allowed
    }
  }
  throw 'config-unreadable'
}

function Assert-ManagedHome([string]$Root) {
  Assert-ContainedFile $Root '.jieshangai/launch/codex-terminal.cmd'
  foreach ($key in $script:ManagedKeys) {
    Assert-ContainedFile $Root $key
    Assert-ContainedFile $Root ($key + '.jieshangai.bak')
  }
  foreach ($name in @('backup-manifest.tsv') + $script:SiteFiles) {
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
  if ([IO.File]::Exists($Path)) {
    [IO.File]::Replace($Temp, $Path, [NullString]::Value)
  } else {
    [IO.File]::Move($Temp, $Path)
  }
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

function Write-Utf8File([string]$Path, [string]$Text) {
  $dir = Split-Path -Parent $Path
  [void][IO.Directory]::CreateDirectory($dir)
  $tmp = Join-Path $dir ('.jieshangai.' + [Guid]::NewGuid().ToString('N'))
  $utf8 = New-Object System.Text.UTF8Encoding $false
  try {
    [IO.File]::WriteAllText($tmp, $Text, $utf8)
    Publish-TempFile $tmp $Path
  } finally {
    if ([IO.File]::Exists($tmp)) { [IO.File]::Delete($tmp) }
  }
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

# -split on a newline pattern is a no-op in this PowerShell, so use String.Split.
function Split-TextLines([string]$Text) {
  if ([string]::IsNullOrEmpty($Text)) { return @() }
  $norm = $Text.Replace("`r`n", "`n").Replace("`r", "`n")
  return @($norm.Split([char]10))
}

function Remove-MarkedBlock([string]$Text, [string]$Start, [string]$End) {
  $lines = @(Split-TextLines $Text)
  $out = New-Object System.Collections.Generic.List[string]
  $pending = -1
  $changed = $false
  foreach ($line in $lines) {
    $t = $line.TrimEnd("`r")
    if ($t -ceq $Start) { $pending = $out.Count }
    if ($t -ceq $End -and $pending -ge 0) {
      $out.RemoveRange($pending, $out.Count - $pending)
      $pending = -1
      $changed = $true
      continue
    }
    $out.Add($t)
  }
  if (-not $changed) { return $Text }
  return ($out -join "`n")
}

function Update-MarkedFile([string]$Path, [string]$Start, [string]$End) {
  if (-not (Test-Path -LiteralPath $Path -PathType Leaf)) { return }
  $text = [IO.File]::ReadAllText($Path)
  if ($text.IndexOf($Start, [StringComparison]::Ordinal) -lt 0) { return }
  $out = Remove-MarkedBlock $text $Start $End
  if ($out -ceq $text) { return }
  $out = $out.TrimEnd("`n") + "`n"
  if ($out -cne $text) { Write-Utf8File $Path $out }
}

function Test-ClaudeRelayOwner($EnvObject, [string]$RecordedOrigin) {
  $base = $EnvObject.PSObject.Properties['ANTHROPIC_BASE_URL']
  if ($null -eq $base -or $base.Value -isnot [string] -or [string]::IsNullOrWhiteSpace($base.Value)) { return $false }
  $url = $base.Value.Trim().TrimEnd('/') -creplace '/v1$', ''
  $origin = $env:RELAY_SITE_ORIGIN
  if ([string]::IsNullOrWhiteSpace($origin)) { $origin = $RecordedOrigin }
  if ([string]::IsNullOrWhiteSpace($origin)) { $origin = 'https://jieshangai.com' }
  $origin = $origin.Trim().TrimEnd('/') -creplace '/v1$', ''
  if ($url -ceq $origin) { return $true }
  $uri = $null
  return [Uri]::TryCreate($url, [UriKind]::Absolute, [ref]$uri) -and
    $uri.Scheme -eq 'https' -and -not $uri.UserInfo -and $uri.Authority -in @('jieshangai.com', 'www.jieshangai.com')
}

function Remove-ClaudeKeys([string]$Path, [string]$RecordedOrigin) {
  if (-not (Test-Path -LiteralPath $Path)) { return }
  $raw = [IO.File]::ReadAllText($Path)
  if ([string]::IsNullOrWhiteSpace($raw)) { return }
  $data = $raw | ConvertFrom-Json
  if ($null -eq $data -or $data -is [System.Array]) { return }
  $drop = @(
    'ANTHROPIC_BASE_URL',
    'ANTHROPIC_AUTH_TOKEN',
    'ANTHROPIC_API_KEY',
    'ANTHROPIC_MODEL',
    'ANTHROPIC_DEFAULT_SONNET_MODEL',
    'ANTHROPIC_DEFAULT_OPUS_MODEL',
    'ANTHROPIC_DEFAULT_HAIKU_MODEL',
    'CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC',
    'DISABLE_TELEMETRY',
    'DISABLE_ERROR_REPORTING'
  )
  if (-not $data.PSObject.Properties['env'] -or $data.env -isnot [PSCustomObject]) { return }
  if (-not (Test-ClaudeRelayOwner $data.env $RecordedOrigin)) { return }
  $changed = $false
  foreach ($name in $drop) {
    $prop = $data.env.PSObject.Properties[$name]
    if ($null -ne $prop) {
      $data.env.PSObject.Properties.Remove($name)
      $changed = $true
    }
  }
  if (-not $changed) { return }
  if (@($data.env.PSObject.Properties).Count -eq 0) {
    $data.PSObject.Properties.Remove('env')
  }
  $json = ConvertTo-Json -InputObject $data -Depth 100
  Write-Utf8File $Path ($json.TrimEnd() + "`n")
}

function Test-CodexKeyOwner([string]$Record, [string]$Value) {
  if ([string]::IsNullOrEmpty($Value)) { return $false }
  $escaped = $Value.Replace("'", "'\''")
  return $Record -ceq ('export ' + $script:CodexEnvName + "='" + $escaped + "'")
}

function Clear-CodexEnv([string]$Root) {
  if (Test-TrialHome) { return }
  $path = Join-Path $Root '.jieshangai/codex.env'
  if (-not [IO.File]::Exists($path)) { return }
  $record = [IO.File]::ReadAllText($path).TrimEnd([char]13, [char]10)
  $name = $script:CodexEnvName
  # Another workspace or a later manual edit can own either value.
  if (Test-CodexKeyOwner $record ([Environment]::GetEnvironmentVariable($name, 'User'))) {
    [Environment]::SetEnvironmentVariable($name, $null, 'User')
  }
  $item = 'Env:' + $name
  if (Test-CodexKeyOwner $record ([Environment]::GetEnvironmentVariable($name))) {
    Remove-Item -LiteralPath $item -ErrorAction SilentlyContinue
  }
}

function Remove-PersistentToolPath {
  if (Test-TrialHome) { return }
  $dir = Join-Path (Join-Path (Get-ConfRoot) '.jieshangai') 'tools\bin'
  $key = $null
  try {
    foreach ($write in $false,$true) {
      $key = [Microsoft.Win32.Registry]::CurrentUser.OpenSubKey('Environment', $write)
      if ($null -eq $key) { return }
      $raw = $key.GetValue('Path', $null, [Microsoft.Win32.RegistryValueOptions]::DoNotExpandEnvironmentNames)
      if ($raw -isnot [string]) { return }
      $parts = @($raw -split ';' | Where-Object { $_.Trim().TrimEnd('\','/') -ine $dir })
      $next = $parts -join ';'
      if ($next -ceq $raw) { return }
      if (-not $write) { $key.Close(); $key = $null }
    }
    $key.SetValue('Path', $next, $key.GetValueKind('Path'))
  } catch { } finally {
    if ($null -ne $key) { $key.Close() }
  }
}

function Remove-SiteFiles([string]$Root) {
  $dir = Join-Path $Root '.jieshangai'
  $legacy = Join-Path $dir 'launch/codex-terminal.cmd'
  if (Test-Path -LiteralPath $legacy -PathType Leaf) {
    Assert-ContainedFile $Root '.jieshangai/launch/codex-terminal.cmd'
    if ((Get-Item -LiteralPath $legacy -Force).Length -le 512) {
      $prefix = '@echo off' + "`r`n" + 'set "PATH=%~dp0..\tools\bin;%PATH%"' + "`r`n" + 'set "JIESHANGAI_CODEX_KEY='
      $suffix = '"' + "`r`n" + 'call "%~dp0..\tools\bin\codex.cmd"' + "`r`n"
      $pattern = '\A' + [regex]::Escape($prefix) + '[A-Za-z0-9._~+/=-]{1,200}' + [regex]::Escape($suffix) + '\z'
      if ([Text.Encoding]::ASCII.GetString([IO.File]::ReadAllBytes($legacy)) -cmatch $pattern) {
        [IO.File]::Delete($legacy)
      }
    }
  }
  Remove-UnusedCatalog $Root
  foreach ($name in $script:SiteFiles) {
    if ($name -eq 'codex-catalog.json') { continue }
    $path = Join-Path $dir $name
    if (Test-Path -LiteralPath $path) {
      Remove-Item -LiteralPath $path -Force
    }
  }
}

function Remove-DirIfEmpty([string]$Dir) {
  if (Test-Path -LiteralPath $Dir) {
    $left = Get-ChildItem -LiteralPath $Dir -Force -ErrorAction SilentlyContinue | Select-Object -First 1
    if ($null -eq $left) {
      Remove-Item -LiteralPath $Dir -Force
    }
  }
}

function Get-FileSha([string]$Path) {
  return (Get-FileHash -LiteralPath $Path -Algorithm SHA256).Hash.ToLowerInvariant()
}

function Test-Confirmed {
  if (@('1', 'true', 'yes', 'y') -contains "$($env:RELAY_CONFIRM)".Trim().ToLowerInvariant()) { return $true }
  Write-Host -NoNewline $script:EditedPrompt
  try {
    $ans = [Console]::ReadLine()
  } catch {
    Write-Host ''
    return $false
  }
  if ($null -eq $ans) { Write-Host ''; return $false }
  return @('y', 'yes') -contains $ans.Trim().ToLowerInvariant()
}

function Remove-IfLeftEmpty([string]$Path) {
  if (-not (Test-Path -LiteralPath $Path -PathType Leaf)) { return }
  $t = [IO.File]::ReadAllText($Path)
  # Windows PowerShell 5.1 renders an empty object as a multi-line "{ }";
  # fold whitespace so both layouts count as empty.
  if ($t -eq '' -or $t -eq "`n" -or (($t -replace '\s', '') -eq '{}')) { Remove-Item -LiteralPath $Path -Force }
}

function Test-MalformedConfig([string]$Key, [string]$Path) {
  $text = [IO.File]::ReadAllText($Path)
  try {
    if ($Key -eq '.claude/settings.json') {
      return (ConvertFrom-Json -InputObject $text) -isnot [PSCustomObject]
    }
    $null = Edit-CodexText $text -Clear
    return $false
  } catch {
    return $true
  }
}

function Save-RecoveryCopy([string]$Site, [string]$Path) {
  $prefix = [IO.Path]::GetFileName($Path) + '.recovery.'
  $bytes = [IO.File]::ReadAllBytes($Path)
  $copy = Join-Path $Site ($prefix + [Guid]::NewGuid().ToString('N'))
  if ([IO.Path]::DirectorySeparatorChar -eq '/') {
    $copy = & mktemp (Join-Path $Site ($prefix + 'XXXXXX'))
    if ($LASTEXITCODE -ne 0) { throw 'config-unreadable' }
  } else {
    # Set the ACL on the empty, newly-created copy only. Never edit its parent.
    [IO.File]::Open($copy, [IO.FileMode]::CreateNew, [IO.FileAccess]::Write, [IO.FileShare]::None).Dispose()
  }
  try {
    if ([IO.Path]::DirectorySeparatorChar -ne '/') {
      $acl = [Security.AccessControl.FileSecurity]::new()
      $acl.SetAccessRuleProtection($true, $false)
      $acl.AddAccessRule([Security.AccessControl.FileSystemAccessRule]::new(
        [Security.Principal.WindowsIdentity]::GetCurrent().User, 'FullControl', 'Allow'))
      Set-Acl -LiteralPath $copy -AclObject $acl -ErrorAction Stop
    }
    [IO.File]::WriteAllBytes($copy, $bytes)
  } catch {
    [IO.File]::Delete($copy)
    throw
  }
}

function Invoke-RelayUninstall {
  $root = [IO.Path]::GetFullPath((Get-ConfRoot))
  Assert-ManagedHome $root
  $site = Join-Path $root '.jieshangai'
  $manifest = Join-Path $site 'backup-manifest.tsv'
  $entries = Read-Manifest $root
  $recordedOrigin = ''
  if (Test-Path -LiteralPath $manifest -PathType Leaf) {
    # Close the reader before replacing or deleting the manifest on Windows.
    foreach ($line in [IO.File]::ReadAllLines($manifest)) {
      if ($line.StartsWith($script:ClaudeOriginPrefix, [StringComparison]::Ordinal)) {
        $recordedOrigin = $line.Substring($script:ClaudeOriginPrefix.Length)
        break
      }
    }
  }
  $restore = @{}
  $native = @{}
  $edited = @{}
  $claude = '.claude/settings.json'
  $codex = '.codex/config.toml'
  foreach ($e in $entries.Values) {
    $p = Join-Path $root $e[0]
    $bak = $p + '.jieshangai.bak'
    $hash = if (Test-Path -LiteralPath $p -PathType Leaf) { Get-FileSha $p } else { '' }
    if ($e[1] -eq '1' -and $hash -and $hash -eq $e[2]) {
      $native[$e[0]] = $true
    } elseif ($e[3] -ne '-' -and $hash -ne $e[3]) {
      $edited[$e[0]] = $true
    } elseif ($e[3] -eq '-' -and $hash -and $e[0] -in @($claude, $codex) -and (Test-MalformedConfig $e[0] $p)) {
      $edited[$e[0]] = $true
    }
    if ($e[1] -eq '1' -and (Test-Path -LiteralPath $bak -PathType Leaf) -and (Get-FileSha $bak) -eq $e[2]) {
      $restore[$e[0]] = $bak
    }
  }
  if ($edited.Count -gt 0 -and -not (Test-Confirmed)) {
    Say $script:DeclinedMsg
    return 1
  }
  $codexPath = Join-Path $root $codex
  $codexEdit = $null
  if (-not $native.ContainsKey($codex) -and -not $restore.ContainsKey($codex) -and (Test-Path -LiteralPath $codexPath -PathType Leaf)) {
    $text = [IO.File]::ReadAllText($codexPath)
    if ($text.Contains('jieshangai')) {
      $out = Edit-CodexText $text -Clear
      if ($out -cne $text) { $codexEdit = $out }
    }
  }
  foreach ($key in @($claude, $codex, '.bashrc', '.zshrc')) {
    $path = Join-Path $root $key
    if ($edited.ContainsKey($key) -and $restore.ContainsKey($key) -and
        (Test-Path -LiteralPath $path -PathType Leaf)) {
      Save-RecoveryCopy $site $path
    }
  }

  Say '正在清掉本站写上的连接……'
  if (-not $native.ContainsKey($claude) -and -not $restore.ContainsKey($claude) -and ($entries.ContainsKey($claude) -or -not (Test-Path -LiteralPath $manifest))) {
    Remove-ClaudeKeys (Join-Path $root $claude) $recordedOrigin
  }
  if ($null -ne $codexEdit) { Write-Utf8File $codexPath $codexEdit }
  foreach ($key in @('.zshrc', '.bashrc')) {
    if (-not $restore.ContainsKey($key) -and -not $native.ContainsKey($key)) {
      Update-MarkedFile (Join-Path $root $key) $script:RcStart $script:RcEnd
    }
  }
  foreach ($e in $entries.Values) {
    $p = Join-Path $root $e[0]
    if ($restore.ContainsKey($e[0])) {
      Copy-AtomicFile $restore[$e[0]] $p $e[2]
    } elseif ($e[1] -eq '0') {
      Remove-IfLeftEmpty $p
    }
  }
  Clear-CodexEnv $root
  Remove-SiteFiles $root
  Remove-PersistentToolPath
  if (Test-Path -LiteralPath $manifest) { Remove-Item -LiteralPath $manifest -Force }
  foreach ($bak in $restore.Values) { Remove-Item -LiteralPath $bak -Force }
  $used = $restore.Count -gt 0
  Remove-DirIfEmpty $site
  if ($used) { Say $script:RestoredMsg } else { Say $script:NoBackupMsg }
  return 0
}

$relayExit = 1
try {
  $relayExit = Invoke-RelayUninstall
} catch {
  Say '清连接的时候出错了，请稍后再试。'
  $relayExit = 1
}

if ($PSCommandPath) {
  exit $relayExit
}
