cmake_minimum_required(VERSION 3.16)
project(ldq-remote-linux LANGUAGES CXX)

set(CMAKE_CXX_STANDARD 20)
set(CMAKE_CXX_STANDARD_REQUIRED ON)
set(CMAKE_CXX_EXTENSIONS OFF)

find_package(Threads REQUIRED)
find_package(PkgConfig REQUIRED)

pkg_check_modules(X11 REQUIRED x11)
pkg_check_modules(XEXT REQUIRED xext)
pkg_check_modules(XTST REQUIRED xtst)
pkg_check_modules(XDAMAGE REQUIRED xdamage)
pkg_check_modules(XFIXES REQUIRED xfixes)
pkg_check_modules(XRANDR REQUIRED xrandr)

pkg_check_modules(AVCODEC REQUIRED libavcodec)
pkg_check_modules(AVUTIL REQUIRED libavutil)
pkg_check_modules(SWSCALE REQUIRED libswscale)
pkg_check_modules(PULSE_SIMPLE REQUIRED libpulse-simple)

add_executable(ldq-remote-streamer
    src/streamer/streamer_main.cpp
    src/streamer/x11_backend.cpp
    src/streamer/video_encoder.cpp
    src/streamer/clipboard_sync.cpp
    src/streamer/audio_capture.cpp
)

target_include_directories(ldq-remote-streamer PRIVATE
    ${CMAKE_CURRENT_SOURCE_DIR}/src/common
    ${CMAKE_CURRENT_SOURCE_DIR}/src/streamer
    ${X11_INCLUDE_DIRS}
    ${XEXT_INCLUDE_DIRS}
    ${XTST_INCLUDE_DIRS}
    ${XDAMAGE_INCLUDE_DIRS}
    ${XFIXES_INCLUDE_DIRS}
    ${XRANDR_INCLUDE_DIRS}
    ${AVCODEC_INCLUDE_DIRS}
    ${AVUTIL_INCLUDE_DIRS}
    ${SWSCALE_INCLUDE_DIRS}
    ${PULSE_SIMPLE_INCLUDE_DIRS}
)

target_compile_options(ldq-remote-streamer PRIVATE
    -Wall -Wextra -Wpedantic -Wno-unused-parameter
    ${X11_CFLAGS_OTHER}
    ${XEXT_CFLAGS_OTHER}
    ${XTST_CFLAGS_OTHER}
    ${XDAMAGE_CFLAGS_OTHER}
    ${XFIXES_CFLAGS_OTHER}
    ${XRANDR_CFLAGS_OTHER}
    ${AVCODEC_CFLAGS_OTHER}
    ${AVUTIL_CFLAGS_OTHER}
    ${SWSCALE_CFLAGS_OTHER}
    ${PULSE_SIMPLE_CFLAGS_OTHER}
)

target_link_libraries(ldq-remote-streamer PRIVATE
    Threads::Threads
    ${X11_LIBRARIES}
    ${XEXT_LIBRARIES}
    ${XTST_LIBRARIES}
    ${XDAMAGE_LIBRARIES}
    ${XFIXES_LIBRARIES}
    ${XRANDR_LIBRARIES}
    ${AVCODEC_LIBRARIES}
    ${AVUTIL_LIBRARIES}
    ${SWSCALE_LIBRARIES}
    ${PULSE_SIMPLE_LIBRARIES}
)

target_link_directories(ldq-remote-streamer PRIVATE
    ${X11_LIBRARY_DIRS}
    ${XEXT_LIBRARY_DIRS}
    ${XTST_LIBRARY_DIRS}
    ${XDAMAGE_LIBRARY_DIRS}
    ${XFIXES_LIBRARY_DIRS}
    ${XRANDR_LIBRARY_DIRS}
    ${AVCODEC_LIBRARY_DIRS}
    ${AVUTIL_LIBRARY_DIRS}
    ${SWSCALE_LIBRARY_DIRS}
    ${PULSE_SIMPLE_LIBRARY_DIRS}
)
