param(
  [string]$RimeIceDir = "",
  [string]$RimeWinToolsBin = "",
  [string]$RimeWinToolsLib = "",
  [string]$WorkDir = "",
  [string]$OutAssetsDir = ""
)

$ErrorActionPreference = "Stop"
$repoRoot = (Resolve-Path (Join-Path $PSScriptRoot "..\..")).Path
if (-not $OutAssetsDir) {
  $OutAssetsDir = Join-Path $repoRoot "app\src\main\assets\rime"
}
if (-not $RimeIceDir) { throw "-RimeIceDir is required" }
if (-not $RimeWinToolsBin) { throw "-RimeWinToolsBin is required" }
if (-not $RimeWinToolsLib) { throw "-RimeWinToolsLib is required" }
if (-not $WorkDir) { throw "-WorkDir is required" }

$stage = Join-Path $WorkDir "stage"
$outBuild = Join-Path $stage "build"
if (Test-Path $stage) { Remove-Item -Recurse -Force $stage }
New-Item -ItemType Directory -Force -Path $stage, (Join-Path $stage "cn_dicts"), (Join-Path $stage "en_dicts"), $OutAssetsDir | Out-Null

# 1. Copy simplified Chinese dicts (complete cn_dicts including 8105, 41448, base, ext, tencent, others)
Copy-Item -Force "$RimeIceDir\cn_dicts\*.dict.yaml" (Join-Path $stage "cn_dicts")
Copy-Item -Force "$RimeIceDir\en_dicts\*" (Join-Path $stage "en_dicts")
Copy-Item -Force "$RimeIceDir\rime_ice.dict.yaml" $stage
Copy-Item -Force "$RimeIceDir\melt_eng.dict.yaml" $stage
Copy-Item -Force "$RimeIceDir\melt_eng.schema.yaml" $stage
Copy-Item -Force "$RimeIceDir\custom_phrase.txt" $stage
Copy-Item -Force "$RimeIceDir\symbols_v.yaml" $stage
Copy-Item -Force "$RimeIceDir\symbols_caps_v.yaml" $stage

# Keep 41448 disabled (matching upstream rime-ice default): it adds 46k rare/traditional/Ext-B+ chars
# (15,465 non-BMP), which frequently render as tofu boxes on Android fonts and inside TerminalView.
$dictContent = Get-Content -Raw -Encoding UTF8 (Join-Path $stage "rime_ice.dict.yaml")

# Add ultra-low-weight literal fallback entries for non-pinyin letters (u, i, v) so full pinyin
# keeps segmenting the rest of the input like Microsoft Pinyin (e.g. uhnihao -> u'h'ni'hao -> u嗨你好).
$literalDict = @"
# LDQ literal fallback syllables (lowest priority)
---
name: ldq_literal_fallback
version: "2026-12-19"
sort: by_weight
...
u`tu`t1
i`ti`t1
v`tv`t1
"@
Set-Content -Path (Join-Path $stage "cn_dicts\ldq_literal_fallback.dict.yaml") -Value $literalDict -Encoding utf8NoBOM -NoNewline
$dictContent = $dictContent -replace '(?m)^(\s*)-\s*cn_dicts/others(.*)$', "`$1- cn_dicts/others`$2`n`$1- cn_dicts/ldq_literal_fallback"
Set-Content -Path (Join-Path $stage "rime_ice.dict.yaml") -Value $dictContent -Encoding utf8NoBOM -NoNewline

# 2. Write clean PC-oriented default.yaml (9 candidates, no Lua/OpenCC/t9)
$defaultYaml = @'
# LDQ Remote Terminal - Rime default settings (PC physical keyboard)
config_version: '2026-12-19'

schema_list:
  - schema: rime_ice
  - schema: double_pinyin
  - schema: double_pinyin_flypy
  - schema: double_pinyin_mspy
  - schema: double_pinyin_sogou
  - schema: double_pinyin_abc
  - schema: double_pinyin_ziguang
  - schema: double_pinyin_jiajia

menu:
  page_size: 9

switcher:
  caption: 「方案选单」
  hotkeys:
    - F4
  save_options:
    - ascii_punct
    - full_shape
  fold_options: true
  abbreviate_options: true
  option_list_separator: ' / '

ascii_composer:
  good_old_caps_lock: true
  switch_key:
    Caps_Lock: clear
    Shift_L: noop
    Shift_R: noop
    Control_L: noop
    Control_R: noop

navigator:
  bindings:
    Left: left_by_char_no_loop
    Right: right_by_char_no_loop
    Shift+Left: left_by_syllable
    Shift+Right: right_by_syllable

punctuator:
  digit_separators: ",.:"
  full_shape:
    ' ' : { commit: '　' }
    ',' : { commit: ， }
    '.' : { commit: 。 }
    '<' : [ 《, 〈, «, ‹ ]
    '>' : [ 》, 〉, », › ]
    '/' : [ ／, ÷ ]
    '?' : { commit: ？ }
    ';' : { commit: ； }
    ':' : { commit: ： }
    '''' : { pair: [ '‘', '’' ] }
    '"' : { pair: [ '“', '”' ] }
    '\' : [ 、, ＼ ]
    '|' : [ ·, ｜, '§', '¦' ]
    '`' : ｀
    '~' : ～
    '!' : { commit: ！ }
    '@' : [ ＠ ]
    '#' : [ ＃ ]
    '%' : [ ％, '°', '℃' ]
    '$' : [ ￥, '$', '€', '£', '¥', '¢', '¤' ]
    '^' : { commit: …… }
    '&' : ＆
    '*' : [ ＊, ·, ・, ×, ※ ]
    '(' : （
    ')' : ）
    '-' : －
    '_' : ——
    '+' : ＋
    '=' : ＝
    '[' : [ 「, 【, 〔, ［ ]
    ']' : [ 」, 】, 〕, ］ ]
    '{' : [ 『, 〖, ｛ ]
    '}' : [ 』, 〗, ｝ ]
  half_shape:
    ',' : '，'
    '.' : '。'
    '<' : '《'
    '>' : '》'
    '/' : '/'
    '?' : '？'
    ';' : '；'
    ':' : '：'
    '''' : { pair: [ '‘', '’' ] }
    '"' : { pair: [ '“', '”' ] }
    '\' : '、'
    '|' : '|'
    '`' : '·'
    '~' : '~'
    '!' : '！'
    '@' : '@'
    '#' : '#'
    '%' : '%'
    '$' : '¥'
    '^' : '……'
    '&' : '&'
    '*' : '*'
    '(' : '（'
    ')' : '）'
    '-' : '-'
    '_' : ——
    '+' : '+'
    '=' : '='
    '[' : '【'
    ']' : '】'
    '{' : '「'
    '}' : '」'

recognizer:
  patterns:
    email: "^[A-Za-z][-_.0-9A-Za-z]*@.*$"
    url: "^(www[.]|https?:|ftp[.:]|mailto:|file:).*$|^[a-z]+[.].+$"
    underscore: "^[A-Za-z]+_.*"

key_binder:
  bindings:
    - { when: composing, accept: Shift+Tab, send: Shift+Left }
    - { when: composing, accept: Tab, send: Shift+Right }
    - { when: composing, accept: Alt+Left, send: Shift+Left }
    - { when: composing, accept: Alt+Right, send: Shift+Right }
    - { when: has_menu, accept: minus, send: Page_Up }
    - { when: has_menu, accept: equal, send: Page_Down }
    - { when: always, toggle: ascii_punct, accept: Control+period }
    - { when: composing, accept: KP_0, send: 0 }
    - { when: composing, accept: KP_1, send: 1 }
    - { when: composing, accept: KP_2, send: 2 }
    - { when: composing, accept: KP_3, send: 3 }
    - { when: composing, accept: KP_4, send: 4 }
    - { when: composing, accept: KP_5, send: 5 }
    - { when: composing, accept: KP_6, send: 6 }
    - { when: composing, accept: KP_7, send: 7 }
    - { when: composing, accept: KP_8, send: 8 }
    - { when: composing, accept: KP_9, send: 9 }
    - { when: composing, accept: KP_Decimal, send: period }
    - { when: composing, accept: KP_Multiply, send: asterisk }
    - { when: composing, accept: KP_Add, send: plus }
    - { when: composing, accept: KP_Subtract, send: minus }
    - { when: composing, accept: KP_Divide, send: slash }
    - { when: composing, accept: KP_Enter, send: Return }
'@
Set-Content -Path (Join-Path $stage "default.yaml") -Value $defaultYaml -Encoding utf8NoBOM -NoNewline

# 3. Copy & strip all no_lua_schema files (remove radical_pinyin, emoji, traditionalization)
function Strip-RimeSchema([string]$Text) {
  $lines = $Text -split "\r?\n"
  $out = New-Object System.Collections.Generic.List[string]
  $skipBlock = $false
  $skipSwitchItem = $false

  foreach ($line in $lines) {
    # Top-level YAML section detection (column 0 identifier:)
    if ($line -match '^(emoji|traditionalize|radical_lookup|radical_reverse_lookup):') {
      $skipBlock = $true
      $skipSwitchItem = $false
      continue
    }
    if ($skipBlock) {
      if ($line -match '^[A-Za-z_#]' -and $line -notmatch '^#') {
        $skipBlock = $false
      } elseif ($line -match '^#') {
        # Could be comment before next top-level block; stay skipped only if indented or section comment
        continue
      } else {
        continue
      }
    }

    # Remove unwanted switch entries (traditionalization, emoji)
    if ($line -match '^\s*-\s*name:\s*(traditionalization|emoji)\b') {
      $skipSwitchItem = $true
      continue
    }
    if ($skipSwitchItem) {
      if ($line -match '^\s*-\s*name:' -or ($line -match '^[A-Za-z_]' -and $line -notmatch '^\s')) {
        $skipSwitchItem = $false
      } elseif ($line -match '^\s*(states:|reset:|abbrev:)') {
        continue
      } else {
        $skipSwitchItem = $false
      }
    }

    # Remove single-line references to radical_pinyin, emoji, traditionalize
    if ($line -match '^\s*-\s*radical_pinyin\b') { continue }
    if ($line -match '^\s*-\s*affix_segmentor@radical_lookup\b') { continue }
    if ($line -match '^\s*-\s*table_translator@radical_lookup\b') { continue }
    if ($line -match '^\s*-\s*reverse_lookup_filter@radical_reverse_lookup\b') { continue }
    if ($line -match '^\s*-\s*simplifier@emoji\b') { continue }
    if ($line -match '^\s*-\s*simplifier@traditionalize\b') { continue }
    if ($line -match '^\s*radical_lookup:\s*') { continue }
    # Restrict v-prefix symbol lookup to digits only (v1..v10) so v+letters (vnihao, vvnihao, vvv, zxhvbn)
    # neither emit emojis nor kill pinyin segmentation for the rest of the input.
    $line = $line -replace '(\bpunct:\s*)"\^v\(\[0-9\]\|10\|\[A-Za-z\]\+\)\$"', '$1"^v([0-9]|10)$"'

    $out.Add($line)
  }
  return ($out -join "`n") + "`n"
}

Get-ChildItem "$RimeIceDir\others\no_lua_schema\*.schema.yaml" | ForEach-Object {
  $raw = Get-Content -Raw -Encoding UTF8 $_.FullName
  $clean = Strip-RimeSchema $raw
  # Keep double_pinyin custom_phrase empty/disabled or point safely to custom_phrase
  Set-Content -Path (Join-Path $stage $_.Name) -Value $clean -Encoding utf8NoBOM -NoNewline
}

# Remove comment references to radical_pinyin/emoji/traditionalize just in case (done),
# verify none remain active in YAML
Write-Host "=== Verifying stripped schemas ==="
$leftovers = Select-String -Path "$stage\*.schema.yaml" -Pattern 'radical_pinyin|radical_lookup|radical_reverse_lookup|simplifier@emoji|simplifier@traditionalize|opencc_config:' | Where-Object { $_.Line -notmatch '^\s*#' }
if ($leftovers) {
  $leftovers | ForEach-Object { Write-Warning $_ }
  throw "Unstripped unwanted features remain in schemas!"
}

# 4. Run rime_deployer.exe --build to precompile all .table.bin / .prism.bin / schema configs
Write-Host "=== Running rime_deployer --build ==="
$env:PATH = "$RimeWinToolsLib;$env:PATH"
$deployer = Join-Path $RimeWinToolsBin "rime_deployer.exe"
$sw = [System.Diagnostics.Stopwatch]::StartNew()
& $deployer --build $stage $stage
$sw.Stop()
Write-Host "rime_deployer exit=$LASTEXITCODE elapsed=$($sw.Elapsed.TotalSeconds.ToString('0.0'))s"
if ($LASTEXITCODE -ne 0) { throw "rime_deployer failed" }

Write-Host "=== Precompiled build/ contents ==="
Get-ChildItem $outBuild -File | Sort-Object Length -Descending | Select-Object Name, @{N='KB';E={[math]::Round($_.Length/1KB,1)}}, @{N='MB';E={[math]::Round($_.Length/1MB,2)}} | Format-Table -AutoSize

# 5. Package minimal runtime zip into app/src/main/assets/rime/rime_data.zip
# Note: exclude any *.reverse.bin if generated (not needed without radical_pinyin reverse lookup).
# Also include custom_phrase.txt and en_dicts/cn_en*.txt (used by stabledb translators).
Add-Type -AssemblyName System.IO.Compression
$zipPath = Join-Path $OutAssetsDir "rime_data.zip"
if (Test-Path $zipPath) { Remove-Item -Force $zipPath }

$fs = [System.IO.File]::Create($zipPath)
$zip = New-Object System.IO.Compression.ZipArchive($fs, [System.IO.Compression.ZipArchiveMode]::Create, $false)

function Add-ZipFile([string]$Src, [string]$EntryName) {
  $entry = $zip.CreateEntry($EntryName.Replace('\','/'), [System.IO.Compression.CompressionLevel]::Optimal)
  $es = $entry.Open()
  $in = [System.IO.File]::OpenRead($Src)
  $in.CopyTo($es)
  $in.Dispose()
  $es.Dispose()
}

Get-ChildItem $outBuild -File | Where-Object {
  $_.Name -notlike '*.reverse.bin' -and $_.Name -ne 'installation.yaml' -and $_.Name -ne 'user.yaml'
} | ForEach-Object {
  Add-ZipFile $_.FullName ("build/" + $_.Name)
}
# Keep default.yaml / custom_phrase.txt / en_dicts/cn_en*.txt for runtime reference & stabledb
Add-ZipFile (Join-Path $stage "custom_phrase.txt") "custom_phrase.txt"
Get-ChildItem (Join-Path $stage "en_dicts") -Filter "cn_en*.txt" | ForEach-Object {
  Add-ZipFile $_.FullName ("en_dicts/" + $_.Name)
}
$zip.Dispose()
$fs.Dispose()

# Write stamp so Android knows when to refresh extracted shared assets (preserving user dict!)
$stamp = [DateTimeOffset]::UtcNow.ToUnixTimeSeconds().ToString() + "-" + (Get-FileHash $zipPath -Algorithm SHA256).Hash.Substring(0, 12)
Set-Content -Path (Join-Path $OutAssetsDir "rime_version.txt") -Value $stamp -Encoding ascii -NoNewline

Write-Host "=== PACKAGED rime_data.zip ==="
Get-Item $zipPath | Select-Object FullName, Length, @{N='MB';E={[math]::Round($_.Length/1MB,2)}}
Write-Host "Stamp: $stamp"
