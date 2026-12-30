@echo off
setlocal enabledelayedexpansion
set "OUT_DIR=build\obj\opus-arm64"
set "OUT_LIB=%OUT_DIR%\libopus.a"
if exist "%OUT_LIB%" exit /b 0
if not exist "%OUT_DIR%" mkdir "%OUT_DIR%" || exit /b 1
set "OPUS_DIR=tools/third_party/opus"
set "RSP=%OUT_DIR%\objs.rsp"
if exist "%RSP%" del /q "%RSP%"
echo [opus] Building static libopus 1.5.2 (windows/arm64)...
for %%D in (src celt silk silk\float) do (
  for %%F in (tools\third_party\opus\%%D\*.c) do (
    set "BASE=%%~nF"
    set "OBJ=%OUT_DIR%/!BASE!.o"
    zig cc -target aarch64-windows-gnu -std=c11 -O2 -w -DHAVE_CONFIG_H -DOPUS_BUILD ^
      -I"%OPUS_DIR%" -I"%OPUS_DIR%/include" -I"%OPUS_DIR%/src" -I"%OPUS_DIR%/celt" -I"%OPUS_DIR%/silk" -I"%OPUS_DIR%/silk/float" ^
      -c "%%F" -o "!OBJ!" || exit /b 1
    echo !OBJ!>>"%RSP%"
  )
)
zig ar rcs "%OUT_LIB%" @"%RSP%" || exit /b 1
exit /b 0
