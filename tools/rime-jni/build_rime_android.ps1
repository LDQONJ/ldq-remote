param(
  [string]$LibrimeSrc = "",
  [string]$BoostLibsDir = "",
  [string]$WorkDir = "",
  [string]$NdkDir = "",
  [string]$CmakeExe = "",
  [string]$NinjaExe = "",
  [string]$OutSo = ""
)

$ErrorActionPreference = "Stop"

$repoRoot = (Resolve-Path (Join-Path $PSScriptRoot "..\..")).Path
if (-not $OutSo) {
  $OutSo = Join-Path $repoRoot "app\src\main\jniLibs\arm64-v8a\librime_jni.so"
}
if (-not $LibrimeSrc) { throw "-LibrimeSrc is required" }
if (-not $BoostLibsDir) { throw "-BoostLibsDir is required" }
if (-not $WorkDir) { throw "-WorkDir is required" }
if (-not $NdkDir) {
  foreach ($cand in @($env:ANDROID_NDK_HOME, $env:ANDROID_NDK_ROOT, $env:ANDROID_NDK_LATEST_HOME)) {
    if ($cand -and (Test-Path $cand -PathType Container)) { $NdkDir = $cand; break }
  }
}
if (-not $NdkDir) {
  foreach ($sdkRoot in @($env:ANDROID_HOME, $env:ANDROID_SDK_ROOT)) {
    if ($sdkRoot -and (Test-Path (Join-Path $sdkRoot "ndk") -PathType Container)) {
      $latest = Get-ChildItem (Join-Path $sdkRoot "ndk") -Directory | Sort-Object Name -Descending | Select-Object -First 1
      if ($latest) { $NdkDir = $latest.FullName; break }
    }
  }
}
if (-not $NdkDir -or -not (Test-Path $NdkDir -PathType Container)) {
  throw "Android NDK not found; pass -NdkDir or set ANDROID_NDK_HOME / ANDROID_HOME"
}
if (-not $CmakeExe) {
  $cm = Get-Command cmake -ErrorAction SilentlyContinue
  if ($cm) {
    $CmakeExe = $cm.Source
  } else {
    foreach ($sdkRoot in @($env:ANDROID_HOME, $env:ANDROID_SDK_ROOT)) {
      if ($sdkRoot -and (Test-Path (Join-Path $sdkRoot "cmake") -PathType Container)) {
        $latestCm = Get-ChildItem (Join-Path $sdkRoot "cmake") -Directory | Sort-Object Name -Descending | Select-Object -First 1
        if ($latestCm) {
          $candCm = Join-Path $latestCm.FullName "bin\cmake.exe"
          if (Test-Path $candCm -PathType Leaf) { $CmakeExe = $candCm; break }
        }
      }
    }
  }
}
if (-not $CmakeExe -or -not (Test-Path $CmakeExe -PathType Leaf)) {
  throw "cmake not found; pass -CmakeExe or add cmake to PATH / install Android SDK CMake"
}
if (-not $NinjaExe) {
  $n = Get-Command ninja -ErrorAction SilentlyContinue
  if (-not $n) { throw "ninja not found on PATH; pass -NinjaExe" }
  $NinjaExe = $n.Source
}

$toolchain = Join-Path $NdkDir "build\cmake\android.toolchain.cmake"
$stripExe = Join-Path $NdkDir "toolchains\llvm\prebuilt\windows-x86_64\bin\llvm-strip.exe"
$readobjExe = Join-Path $NdkDir "toolchains\llvm\prebuilt\windows-x86_64\bin\llvm-readobj.exe"
$installDir = Join-Path $WorkDir "install"
$buildRoot = Join-Path $WorkDir "build"
$boostInc = Join-Path $WorkDir "boost-include"
$jniSrc = Join-Path $repoRoot "app\src\main\cpp\rime_jni"

New-Item -ItemType Directory -Force -Path $installDir, $buildRoot | Out-Null

# 1. Aggregate Boost header-only include tree (only libs/*/include/boost)
if (-not (Test-Path (Join-Path $boostInc "boost\version.hpp"))) {
  Write-Host "[1/6] Aggregating Boost headers into $boostInc ..."
  $boostOut = Join-Path $boostInc "boost"
  New-Item -ItemType Directory -Force -Path $boostOut | Out-Null
  Get-ChildItem $BoostLibsDir -Directory | ForEach-Object {
    $srcInc = Join-Path $_.FullName "include\boost"
    if (Test-Path $srcInc) {
      # Fast robocopy merge without erroring on exit code 0..7
      & robocopy $srcInc $boostOut /E /NFL /NDL /NJH /NJS /NC /NS /MT:8 | Out-Null
      if ($LASTEXITCODE -ge 8) { throw "robocopy failed for $srcInc (code=$LASTEXITCODE)" }
    }
  }
  if (-not (Test-Path (Join-Path $boostOut "version.hpp"))) {
    throw "Boost version.hpp missing after header aggregation!"
  }
}

$commonArgs = @(
  "-G", "Ninja",
  "-DCMAKE_MAKE_PROGRAM=$NinjaExe",
  "-DCMAKE_TOOLCHAIN_FILE=$toolchain",
  "-DANDROID_ABI=arm64-v8a",
  "-DANDROID_PLATFORM=android-26",
  "-DANDROID_STL=c++_shared",
  "-DCMAKE_BUILD_TYPE=Release",
  "-DCMAKE_POSITION_INDEPENDENT_CODE=ON",
  "-DCMAKE_INSTALL_PREFIX=$installDir",
  "-DCMAKE_PREFIX_PATH=$installDir",
  "-DCMAKE_C_FLAGS=-O2 -DNDEBUG -ffunction-sections -fdata-sections",
  "-DCMAKE_CXX_FLAGS=-O2 -DNDEBUG -ffunction-sections -fdata-sections",
  "-DCMAKE_POLICY_VERSION_MINIMUM=3.5"
)

function Build-SubProject([string]$Name, [string]$SrcDir, [string[]]$ExtraArgs) {
  $bDir = Join-Path $buildRoot $Name
  Write-Host "[build] $Name ..."
  & $CmakeExe -S $SrcDir -B $bDir @commonArgs @ExtraArgs
  if ($LASTEXITCODE -ne 0) { throw "cmake configure failed for $Name" }
  & $CmakeExe --build $bDir --parallel
  if ($LASTEXITCODE -ne 0) { throw "cmake build failed for $Name" }
  & $CmakeExe --install $bDir
  if ($LASTEXITCODE -ne 0) { throw "cmake install failed for $Name" }
}

# 2. yaml-cpp
Build-SubProject "yaml-cpp" (Join-Path $LibrimeSrc "deps\yaml-cpp") @(
  "-DBUILD_SHARED_LIBS=OFF",
  "-DYAML_BUILD_SHARED_LIBS=OFF",
  "-DYAML_CPP_BUILD_TESTS=OFF",
  "-DYAML_CPP_BUILD_TOOLS=OFF",
  "-DYAML_CPP_BUILD_CONTRIB=OFF",
  "-DYAML_CPP_INSTALL=ON",
  "-DYAML_ENABLE_PIC=ON"
)

# 3. leveldb
Build-SubProject "leveldb" (Join-Path $LibrimeSrc "deps\leveldb") @(
  "-DBUILD_SHARED_LIBS=OFF",
  "-DLEVELDB_BUILD_TESTS=OFF",
  "-DLEVELDB_BUILD_BENCHMARKS=OFF",
  "-DLEVELDB_INSTALL=ON"
)

# 4. marisa-trie
Build-SubProject "marisa-trie" (Join-Path $LibrimeSrc "deps\marisa-trie") @(
  "-DBUILD_SHARED_LIBS=OFF",
  "-DENABLE_TOOLS=OFF",
  "-DENABLE_NATIVE_CODE=OFF",
  "-DBUILD_TESTING=OFF"
)

# 5. opencc (static, no dicts/tools/tests, skip data/ cross-compile python step, reuse marisa)
$openccCmake = Join-Path $LibrimeSrc "deps\opencc\CMakeLists.txt"
$openccText = Get-Content -Raw $openccCmake
if ($openccText -notmatch "OPENCC_SKIP_DATA") {
  $openccText = $openccText -replace '(?m)^add_subdirectory\(data\)\r?$', "if(NOT OPENCC_SKIP_DATA)`n  add_subdirectory(data)`nendif()"
  Set-Content -Path $openccCmake -Value $openccText -Encoding utf8NoBOM -NoNewline
}
$installDirSlash = $installDir.Replace('\', '/')
Build-SubProject "opencc" (Join-Path $LibrimeSrc "deps\opencc") @(
  "-DBUILD_SHARED_LIBS=OFF",
  "-DOPENCC_ENABLE_INSTALL=ON",
  "-DOPENCC_SKIP_DATA=ON",
  "-DENABLE_GTEST=OFF",
  "-DENABLE_BENCHMARK=OFF",
  "-DBUILD_DOCUMENTATION=OFF",
  "-DBUILD_PYTHON=OFF",
  "-DBUILD_OPENCC_JIEBA_PLUGIN=OFF",
  "-DUSE_SYSTEM_MARISA=ON",
  "-DCMAKE_CXX_FLAGS=-O2 -DNDEBUG -ffunction-sections -fdata-sections -I$installDirSlash/include",
  "-DCMAKE_EXE_LINKER_FLAGS=-L$installDirSlash/lib",
  "-DCMAKE_FIND_ROOT_PATH=$installDir",
  "-DCMAKE_FIND_ROOT_PATH_MODE_LIBRARY=BOTH",
  "-DCMAKE_FIND_ROOT_PATH_MODE_INCLUDE=BOTH"
)

# 6. librime (static, no logging, no tests, no plugins)
Build-SubProject "librime" $LibrimeSrc @(
  "-DBUILD_SHARED_LIBS=OFF",
  "-DBUILD_STATIC=ON",
  "-DBUILD_SEPARATE_LIBS=OFF",
  "-DBUILD_MERGED_PLUGINS=OFF",
  "-DBUILD_TEST=OFF",
  "-DBUILD_SAMPLE=OFF",
  "-DBUILD_DATA=OFF",
  "-DENABLE_LOGGING=OFF",
  "-DENABLE_EXTERNAL_PLUGINS=OFF",
  "-DENABLE_THREADING=ON",
  "-DCMAKE_CXX_FLAGS=-O2 -DNDEBUG -ffunction-sections -fdata-sections -DRIME_DLL=",
  "-DBoost_INCLUDE_DIR=$boostInc",
  "-DYamlCpp_STATIC=ON",
  "-DLevelDb_STATIC=ON",
  "-DMarisa_STATIC=ON",
  "-DOpencc_STATIC=ON",
  "-DCMAKE_FIND_ROOT_PATH=$installDir",
  "-DCMAKE_FIND_ROOT_PATH_MODE_LIBRARY=BOTH",
  "-DCMAKE_FIND_ROOT_PATH_MODE_INCLUDE=BOTH"
)

# 7. rime_jni shared library
$jniBuild = Join-Path $buildRoot "rime_jni"
Write-Host "[build] rime_jni ..."
& $CmakeExe -S $jniSrc -B $jniBuild @commonArgs "-DRIME_INSTALL_DIR=$installDir"
if ($LASTEXITCODE -ne 0) { throw "cmake configure failed for rime_jni" }
& $CmakeExe --build $jniBuild --parallel
if ($LASTEXITCODE -ne 0) { throw "cmake build failed for rime_jni" }

$builtSo = Join-Path $jniBuild "librime_jni.so"
if (-not (Test-Path $builtSo)) { throw "Missing $builtSo" }

$outDir = Split-Path -Parent $OutSo
New-Item -ItemType Directory -Force -Path $outDir | Out-Null
Copy-Item -Force $builtSo $OutSo
& $stripExe --strip-unneeded $OutSo
if ($LASTEXITCODE -ne 0) { throw "llvm-strip failed" }

Write-Host "=== BUILT librime_jni.so ==="
Get-Item $OutSo | Select-Object FullName, Length, @{N='MB';E={[math]::Round($_.Length/1MB,2)}}
Write-Host "=== ELF CHECK (LOAD align & NEEDED) ==="
& $readobjExe --program-headers --dynamic-table $OutSo | Select-String -Pattern "Type: PT_LOAD|Alignment:|NEEDED"
