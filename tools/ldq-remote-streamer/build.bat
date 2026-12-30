@echo off
setlocal
if /I "%VSCMD_ARG_TGT_ARCH%"=="x64" (
  where cl >nul 2>nul && goto :build
)
call :setup_msvc || exit /b 1
:build
if not exist "build\stage\windows-amd64" mkdir "build\stage\windows-amd64" || exit /b 1
if not exist "build\obj\ldq-remote-streamer" mkdir "build\obj\ldq-remote-streamer" || exit /b 1
call tools\third_party\opus\build_win_amd64.bat || exit /b 1
set "RC_VER_FLAGS="
if defined LDQ_VER_MAJOR set "RC_VER_FLAGS=/dLDQ_VER_MAJOR=%LDQ_VER_MAJOR% /dLDQ_VER_MINOR=%LDQ_VER_MINOR% /dLDQ_VER_PATCH=%LDQ_VER_PATCH% /dLDQ_VER_BUILD=%LDQ_VER_BUILD%"
rc /nologo %RC_VER_FLAGS% /fo build\obj\ldq-remote-streamer\ldq_streamer.res tools\ldq-remote-streamer\ldq_streamer.rc || exit /b 1
cl /nologo /O2 /EHsc /std:c++20 /utf-8 /DWIN32_LEAN_AND_MEAN /DNOMINMAX /Itools\third_party\opus\include /Fo:build\obj\ldq-remote-streamer\ /Fe:build\stage\windows-amd64\ldq-remote-streamer.exe ^
  tools\ldq-remote-streamer\main.cpp ^
  tools\ldq-remote-streamer\dxgi_capture.cpp ^
  tools\ldq-remote-streamer\mf_encoder.cpp ^
  tools\ldq-remote-streamer\input_inject.cpp ^
  tools\ldq-remote-streamer\virtual_display.cpp ^
  tools\ldq-remote-streamer\audio_capture.cpp ^
  tools\ldq-remote-streamer\clipboard_sync.cpp ^
  /link build\obj\ldq-remote-streamer\ldq_streamer.res build\obj\opus-amd64\opus.lib d3d11.lib dxgi.lib mfplat.lib mfuuid.lib mf.lib user32.lib gdi32.lib imm32.lib ws2_32.lib ole32.lib oleaut32.lib oleacc.lib advapi32.lib setupapi.lib cfgmgr32.lib winmm.lib mmdevapi.lib wtsapi32.lib || exit /b 1
echo Built build\stage\windows-amd64\ldq-remote-streamer.exe
exit /b 0

:setup_msvc
set "VSDEVCMD="
if exist "%ProgramFiles(x86)%\Microsoft Visual Studio\Installer\vswhere.exe" (
  for /f "usebackq delims=" %%I in (`"%ProgramFiles(x86)%\Microsoft Visual Studio\Installer\vswhere.exe" -latest -products * -requires Microsoft.VisualStudio.Component.VC.Tools.x86.x64 -property installationPath`) do (
    if exist "%%I\Common7\Tools\VsDevCmd.bat" set "VSDEVCMD=%%I\Common7\Tools\VsDevCmd.bat"
  )
)
if not defined VSDEVCMD if exist "D:\Microsoft Visual Studio\18\Community\Common7\Tools\VsDevCmd.bat" (
  set "VSDEVCMD=D:\Microsoft Visual Studio\18\Community\Common7\Tools\VsDevCmd.bat"
)
if not defined VSDEVCMD (
  echo [error] Visual Studio C++ x64 toolchain ^(cl.exe / VsDevCmd.bat^) not found.
  exit /b 1
)
call "%VSDEVCMD%" -arch=amd64 -no_logo || exit /b 1
exit /b 0
