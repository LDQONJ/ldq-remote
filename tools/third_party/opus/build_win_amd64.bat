@echo off
setlocal
set "OUT_DIR=build\obj\opus-amd64"
set "OUT_LIB=%OUT_DIR%\opus.lib"
if exist "%OUT_LIB%" exit /b 0
if not exist "%OUT_DIR%" mkdir "%OUT_DIR%" || exit /b 1
set "OPUS_DIR=tools\third_party\opus"
echo [opus] Building static libopus 1.5.2 (windows/amd64)...
cl /nologo /c /O2 /MP /w /DHAVE_CONFIG_H /DOPUS_BUILD ^
  /I"%OPUS_DIR%" /I"%OPUS_DIR%\include" /I"%OPUS_DIR%\src" /I"%OPUS_DIR%\celt" /I"%OPUS_DIR%\silk" /I"%OPUS_DIR%\silk\float" ^
  /Fo:"%OUT_DIR%\\" ^
  "%OPUS_DIR%\src\*.c" ^
  "%OPUS_DIR%\celt\*.c" ^
  "%OPUS_DIR%\silk\*.c" ^
  "%OPUS_DIR%\silk\float\*.c" || exit /b 1
lib /nologo /OUT:"%OUT_LIB%" "%OUT_DIR%\*.obj" || exit /b 1
exit /b 0
