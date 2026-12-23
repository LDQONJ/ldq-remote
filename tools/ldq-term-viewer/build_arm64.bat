@echo off
setlocal
if not exist "build\obj\ldq-term-viewer\vterm_arm64" mkdir "build\obj\ldq-term-viewer\vterm_arm64" || exit /b 1
if not exist "build\stage\windows-arm64" mkdir "build\stage\windows-arm64" || exit /b 1
set "RC_VER_FLAGS="
if defined LDQ_VER_MAJOR set "RC_VER_FLAGS=/dLDQ_VER_MAJOR=%LDQ_VER_MAJOR% /dLDQ_VER_MINOR=%LDQ_VER_MINOR% /dLDQ_VER_PATCH=%LDQ_VER_PATCH% /dLDQ_VER_BUILD=%LDQ_VER_BUILD%"
zig rc %RC_VER_FLAGS% /fo build\obj\ldq-term-viewer\ldq_term_viewer_arm64.res tools\ldq-term-viewer\ldq_term_viewer.rc || exit /b 1

set "VT_INC=tools/ldq-term-viewer/third_party/libvterm/include"
set "VT_SRC=tools/ldq-term-viewer/third_party/libvterm/src"
for %%F in (encoding keyboard mouse parser pen screen state unicode vterm) do (
  zig cc -target aarch64-windows-gnu -std=c11 -O2 -D_CRT_SECURE_NO_WARNINGS -I%VT_INC% -I%VT_SRC% -c %VT_SRC%/%%F.c -o build/obj/ldq-term-viewer/vterm_arm64/%%F.o || exit /b 1
)

zig c++ -target aarch64-windows-gnu -std=c++20 -O2 -s -DUNICODE -D_UNICODE -DWIN32_LEAN_AND_MEAN -DNOMINMAX ^
  -I%VT_INC% -Itools/ldq-term-viewer -municode -Wl,--subsystem,windows ^
  tools/ldq-term-viewer/main.cpp ^
  tools/ldq-term-viewer/pipe_client.cpp ^
  tools/ldq-term-viewer/terminal_buffer.cpp ^
  tools/ldq-term-viewer/term_renderer.cpp ^
  build/obj/ldq-term-viewer/vterm_arm64/encoding.o ^
  build/obj/ldq-term-viewer/vterm_arm64/keyboard.o ^
  build/obj/ldq-term-viewer/vterm_arm64/mouse.o ^
  build/obj/ldq-term-viewer/vterm_arm64/parser.o ^
  build/obj/ldq-term-viewer/vterm_arm64/pen.o ^
  build/obj/ldq-term-viewer/vterm_arm64/screen.o ^
  build/obj/ldq-term-viewer/vterm_arm64/state.o ^
  build/obj/ldq-term-viewer/vterm_arm64/unicode.o ^
  build/obj/ldq-term-viewer/vterm_arm64/vterm.o ^
  build/obj/ldq-term-viewer/ldq_term_viewer_arm64.res ^
  -o build\stage\windows-arm64\ldq-term-viewer.exe ^
  -luser32 -lgdi32 -ld2d1 -ldwrite -ldwmapi -limm32 -lole32 -lshell32 -ladvapi32 || exit /b 1
echo Built build\stage\windows-arm64\ldq-term-viewer.exe
exit /b 0
