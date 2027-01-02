@echo off
setlocal
if /I "%VSCMD_ARG_TGT_ARCH%"=="x64" (
  where cl >nul 2>nul && goto :build
)
call :setup_msvc || exit /b 1
:build
if not exist "build\obj\ldq-term-viewer\vterm" mkdir "build\obj\ldq-term-viewer\vterm" || exit /b 1
if not exist "build\stage\windows-amd64" mkdir "build\stage\windows-amd64" || exit /b 1
set "RC_VER_FLAGS="
if defined LDQ_VER_MAJOR set "RC_VER_FLAGS=/dLDQ_VER_MAJOR=%LDQ_VER_MAJOR% /dLDQ_VER_MINOR=%LDQ_VER_MINOR% /dLDQ_VER_PATCH=%LDQ_VER_PATCH% /dLDQ_VER_BUILD=%LDQ_VER_BUILD%"
rc /nologo %RC_VER_FLAGS% /fo build\obj\ldq-term-viewer\ldq_term_viewer.res tools\ldq-term-viewer\ldq_term_viewer.rc || exit /b 1

set "VT_INC=tools\ldq-term-viewer\third_party\libvterm\include"
set "VT_SRC=tools\ldq-term-viewer\third_party\libvterm\src"
cl /nologo /c /O2 /std:c11 /D_CRT_SECURE_NO_WARNINGS /I%VT_INC% /I%VT_SRC% /Fo:build\obj\ldq-term-viewer\vterm\ ^
  %VT_SRC%\encoding.c ^
  %VT_SRC%\keyboard.c ^
  %VT_SRC%\mouse.c ^
  %VT_SRC%\parser.c ^
  %VT_SRC%\pen.c ^
  %VT_SRC%\screen.c ^
  %VT_SRC%\state.c ^
  %VT_SRC%\unicode.c ^
  %VT_SRC%\vterm.c || exit /b 1

cl /nologo /O2 /EHsc /std:c++20 /utf-8 /DUNICODE /D_UNICODE /DWIN32_LEAN_AND_MEAN /DNOMINMAX /I%VT_INC% /Itools\ldq-term-viewer ^
  /Fo:build\obj\ldq-term-viewer\ ^
  /Fe:build\stage\windows-amd64\ldq-term-viewer.exe ^
  tools\ldq-term-viewer\main.cpp ^
  tools\ldq-term-viewer\pipe_client.cpp ^
  tools\ldq-term-viewer\terminal_buffer.cpp ^
  tools\ldq-term-viewer\term_renderer.cpp ^
  build\obj\ldq-term-viewer\vterm\*.obj ^
  /link /SUBSYSTEM:WINDOWS build\obj\ldq-term-viewer\ldq_term_viewer.res ^
  user32.lib gdi32.lib d2d1.lib dwrite.lib dwmapi.lib imm32.lib ole32.lib shell32.lib advapi32.lib windowscodecs.lib || exit /b 1

echo Built build\stage\windows-amd64\ldq-term-viewer.exe
exit /b 0

:setup_msvc
set "VSDEVCMD="
if exist "%ProgramFiles(x86)%\Microsoft Visual Studio\Installer\vswhere.exe" (
  for /f "usebackq delims=" %%I in (`"%ProgramFiles(x86)%\Microsoft Visual Studio\Installer\vswhere.exe" -latest -products * -requires Microsoft.VisualStudio.Component.VC.Tools.x86.x64 -property installationPath`) do (
    if exist "%%I\Common7\Tools\VsDevCmd.bat" set "VSDEVCMD=%%I\Common7\Tools\VsDevCmd.bat"
  )
)
if not defined VSDEVCMD (
  echo [error] Visual Studio C++ x64 toolchain ^(cl.exe / VsDevCmd.bat^) not found.
  exit /b 1
)
call "%VSDEVCMD%" -arch=amd64 -no_logo || exit /b 1
exit /b 0
