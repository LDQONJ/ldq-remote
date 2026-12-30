@echo off
setlocal
if not exist "build\obj\ldq-remote-viewer" mkdir "build\obj\ldq-remote-viewer" || exit /b 1
if not exist "build\stage\windows-arm64" mkdir "build\stage\windows-arm64" || exit /b 1
call tools\third_party\opus\build_win_arm64.bat || exit /b 1
set "RC_VER_FLAGS="
if defined LDQ_VER_MAJOR set "RC_VER_FLAGS=/dLDQ_VER_MAJOR=%LDQ_VER_MAJOR% /dLDQ_VER_MINOR=%LDQ_VER_MINOR% /dLDQ_VER_PATCH=%LDQ_VER_PATCH% /dLDQ_VER_BUILD=%LDQ_VER_BUILD%"
zig rc %RC_VER_FLAGS% /fo build\obj\ldq-remote-viewer\ldq_viewer_arm64.res tools\ldq-remote-viewer\ldq_viewer.rc || exit /b 1
zig c++ -target aarch64-windows-gnu -std=c++20 -O2 -s -DUNICODE -D_UNICODE -DWIN32_LEAN_AND_MEAN -DNOMINMAX ^
  -Wno-nullability-completeness -municode -Wl,--subsystem,windows -Itools/third_party/opus/include ^
  tools/ldq-remote-viewer/main.cpp ^
  tools/ldq-remote-viewer/rdp_ax_host.cpp ^
  tools/ldq-remote-viewer/direct_stream_host.cpp ^
  tools/ldq-remote-viewer/mf_video_decoder.cpp ^
  tools/ldq-remote-viewer/stream_renderer.cpp ^
  tools/ldq-remote-viewer/remote_audio_player.cpp ^
  tools/ldq-remote-viewer/hud_overlay.cpp ^
  tools/ldq-remote-viewer/shortcut_interceptor.cpp ^
  build/obj/ldq-remote-viewer/ldq_viewer_arm64.res ^
  build/obj/opus-arm64/libopus.a ^
  -o build\stage\windows-arm64\ldq-remote-viewer.exe ^
  -luser32 -lgdi32 -ld2d1 -ldwrite -lwindowscodecs -liphlpapi -lole32 -loleaut32 -luuid -limm32 -lws2_32 -lshell32 -ld3d11 -ldxgi -lmfplat -lmfuuid -lmf -lmmdevapi || exit /b 1
echo Built build\stage\windows-arm64\ldq-remote-viewer.exe
exit /b 0
