@echo off
setlocal
if /I "%VSCMD_ARG_TGT_ARCH%"=="x64" (
  where cl >nul 2>nul && goto :build
)
call :setup_msvc || exit /b 1
:build
if not exist "build\stage\windows-amd64" mkdir "build\stage\windows-amd64" || exit /b 1
if not exist "build\obj\ldq-vdd-keeper" mkdir "build\obj\ldq-vdd-keeper" || exit /b 1
rc /nologo /fo build\obj\ldq-vdd-keeper\ldq_vdd_keeper.res tools\ldq-vdd-keeper\ldq_vdd_keeper.rc || exit /b 1
cl /nologo /O2 /EHsc /std:c++20 /utf-8 /Brepro /DWIN32_LEAN_AND_MEAN /DNOMINMAX /Fo:build\obj\ldq-vdd-keeper\ /Fe:build\stage\windows-amd64\ldq-vdd-keeper.exe ^
  tools\ldq-vdd-keeper\main.cpp ^
  /link /SUBSYSTEM:WINDOWS /Brepro build\obj\ldq-vdd-keeper\ldq_vdd_keeper.res user32.lib gdi32.lib ole32.lib windowscodecs.lib gdiplus.lib advapi32.lib setupapi.lib cfgmgr32.lib wtsapi32.lib || exit /b 1
echo Built build\stage\windows-amd64\ldq-vdd-keeper.exe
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
