@echo off
setlocal
if not exist "build\stage\windows-arm64" mkdir "build\stage\windows-arm64" || exit /b 1
if not exist "build\obj\ldq-remote-streamer" mkdir "build\obj\ldq-remote-streamer" || exit /b 1
call tools\third_party\opus\build_win_arm64.bat || exit /b 1
set "RC_VER_FLAGS="
if defined LDQ_VER_MAJOR set "RC_VER_FLAGS=/dLDQ_VER_MAJOR=%LDQ_VER_MAJOR% /dLDQ_VER_MINOR=%LDQ_VER_MINOR% /dLDQ_VER_PATCH=%LDQ_VER_PATCH% /dLDQ_VER_BUILD=%LDQ_VER_BUILD%"
zig rc %RC_VER_FLAGS% /fo build\obj\ldq-remote-streamer\ldq_streamer_arm64.res tools\ldq-remote-streamer\ldq_streamer.rc || exit /b 1
zig c++ -target aarch64-windows-gnu -std=c++20 -O2 -s -DWIN32_LEAN_AND_MEAN -DNOMINMAX ^
  -Wno-nullability-completeness -Itools/ldq-remote-streamer -Itools/third_party/opus/include ^
  tools/ldq-remote-streamer/main.cpp ^
  tools/ldq-remote-streamer/dxgi_capture.cpp ^
  tools/ldq-remote-streamer/mf_encoder.cpp ^
  tools/ldq-remote-streamer/input_inject.cpp ^
  tools/ldq-remote-streamer/virtual_display.cpp ^
  tools/ldq-remote-streamer/audio_capture.cpp ^
  tools/ldq-remote-streamer/clipboard_sync.cpp ^
  build/obj/ldq-remote-streamer/ldq_streamer_arm64.res ^
  build/obj/opus-arm64/libopus.a ^
  -o build\stage\windows-arm64\ldq-remote-streamer.exe ^
  -ld3d11 -ldxgi -lmfplat -lmfuuid -lmf -luser32 -lgdi32 -limm32 -lws2_32 -lole32 -loleaut32 -loleacc -ladvapi32 -lsetupapi -lcfgmgr32 -lwinmm -lmmdevapi -lwtsapi32 || exit /b 1
echo Built build\stage\windows-arm64\ldq-remote-streamer.exe
exit /b 0
