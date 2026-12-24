@echo off
setlocal
if not exist "build\stage\windows-arm64" mkdir "build\stage\windows-arm64" || exit /b 1
if not exist "build\obj\ldq-vdd-keeper" mkdir "build\obj\ldq-vdd-keeper" || exit /b 1
zig rc /fo build\obj\ldq-vdd-keeper\ldq_vdd_keeper_arm64.res tools\ldq-vdd-keeper\ldq_vdd_keeper.rc || exit /b 1
zig c++ -target aarch64-windows-gnu -std=c++20 -O2 -s -DWIN32_LEAN_AND_MEAN -DNOMINMAX ^
  -Wno-nullability-completeness -municode -Wl,--subsystem,windows -Itools/ldq-vdd-keeper -Itools/ldq-remote-streamer ^
  tools/ldq-vdd-keeper/main.cpp ^
  build/obj/ldq-vdd-keeper/ldq_vdd_keeper_arm64.res ^
  -o build\stage\windows-arm64\ldq-vdd-keeper.exe ^
  -luser32 -lgdi32 -lole32 -lwindowscodecs -lgdiplus -ladvapi32 -lsetupapi -lcfgmgr32 -lwtsapi32 -luuid || exit /b 1
echo Built build\stage\windows-arm64\ldq-vdd-keeper.exe
exit /b 0
