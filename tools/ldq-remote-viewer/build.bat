@echo off
setlocal
if /I "%VSCMD_ARG_TGT_ARCH%"=="x64" (
  where cl >nul 2>nul && goto :build
)
call :setup_msvc || exit /b 1
:build
if not exist "build\obj\ldq-remote-viewer" mkdir "build\obj\ldq-remote-viewer" || exit /b 1
if not exist "build\stage\windows-amd64" mkdir "build\stage\windows-amd64" || exit /b 1
call tools\third_party\opus\build_win_amd64.bat || exit /b 1
set "RC_VER_FLAGS="
if defined LDQ_VER_MAJOR set "RC_VER_FLAGS=/dLDQ_VER_MAJOR=%LDQ_VER_MAJOR% /dLDQ_VER_MINOR=%LDQ_VER_MINOR% /dLDQ_VER_PATCH=%LDQ_VER_PATCH% /dLDQ_VER_BUILD=%LDQ_VER_BUILD%"
rc /nologo %RC_VER_FLAGS% /fo build\obj\ldq-remote-viewer\ldq_viewer.res tools\ldq-remote-viewer\ldq_viewer.rc || exit /b 1
cl /nologo /O2 /EHsc /std:c++20 /utf-8 /DUNICODE /D_UNICODE /DWIN32_LEAN_AND_MEAN /DNOMINMAX /Itools\third_party\opus\include /Fo:build\obj\ldq-remote-viewer\ /Fe:build\stage\windows-amd64\ldq-remote-viewer.exe ^
  tools\ldq-remote-viewer\main.cpp ^
  tools\ldq-remote-viewer\rdp_ax_host.cpp ^
  tools\ldq-remote-viewer\direct_stream_host.cpp ^
  tools\ldq-remote-viewer\mf_video_decoder.cpp ^
  tools\ldq-remote-viewer\stream_renderer.cpp ^
  tools\ldq-remote-viewer\remote_audio_player.cpp ^
  tools\ldq-remote-viewer\hud_overlay.cpp ^
  tools\ldq-remote-viewer\shortcut_interceptor.cpp ^
  /link /SUBSYSTEM:WINDOWS build\obj\ldq-remote-viewer\ldq_viewer.res build\obj\opus-amd64\opus.lib user32.lib gdi32.lib d2d1.lib dwrite.lib windowscodecs.lib iphlpapi.lib ole32.lib oleaut32.lib uuid.lib imm32.lib ws2_32.lib shell32.lib d3d11.lib dxgi.lib mfplat.lib mfuuid.lib mf.lib mmdevapi.lib || exit /b 1
echo Built build\stage\windows-amd64\ldq-remote-viewer.exe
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
