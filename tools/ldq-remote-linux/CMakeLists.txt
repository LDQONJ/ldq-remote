cmake_minimum_required(VERSION 3.16)
project(ldq-remote-linux LANGUAGES C CXX)

set(CMAKE_C_STANDARD 11)
set(CMAKE_C_STANDARD_REQUIRED ON)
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
pkg_check_modules(SWRESAMPLE REQUIRED libswresample)
pkg_check_modules(PULSE REQUIRED libpulse)
pkg_check_modules(PULSE_SIMPLE REQUIRED libpulse-simple)
pkg_check_modules(GTK3 REQUIRED gtk+-3.0)
pkg_check_modules(PANGOCAIRO REQUIRED pangocairo)
pkg_check_modules(PANGOFT2 REQUIRED pangoft2)
pkg_check_modules(FONTCONFIG REQUIRED fontconfig)
pkg_check_modules(GDK_PIXBUF REQUIRED gdk-pixbuf-2.0)
pkg_check_modules(GIO REQUIRED gio-2.0 gio-unix-2.0)

option(LDQ_ENABLE_WAYLAND_MUTTER "Build native Wayland (Mutter ScreenCast/RemoteDesktop + PipeWire) streamer backend" ON)
option(LDQ_ENABLE_WAYLAND_PORTAL "Build generic Wayland (XDG Desktop Portal RemoteDesktop/ScreenCast + PipeWire) streamer backend" ON)
if(LDQ_ENABLE_WAYLAND_MUTTER OR LDQ_ENABLE_WAYLAND_PORTAL)
    pkg_check_modules(PIPEWIRE REQUIRED libpipewire-0.3)
else()
    pkg_check_modules(PIPEWIRE QUIET libpipewire-0.3)
endif()
if(LDQ_ENABLE_WAYLAND_PORTAL)
    pkg_check_modules(STREAMER_WL_CLIENT REQUIRED wayland-client)
endif()

# Shared embedded Opus static library used by both ldq-remote-streamer (host mic decode)
# and ldq-remote-viewer (client mic encode).
include(${CMAKE_CURRENT_SOURCE_DIR}/../third_party/opus/opus_sources.cmake)

set(LDQ_STREAMER_SOURCES
    src/streamer/streamer_main.cpp
    src/streamer/x11_backend.cpp
    src/streamer/x11_display_config.cpp
    src/streamer/caret_probe.cpp
    src/streamer/video_encoder.cpp
    src/streamer/clipboard_sync.cpp
    src/streamer/audio_capture.cpp
    src/streamer/microphone_sink.cpp
    src/streamer/privacy_manager.cpp
)
if(LDQ_ENABLE_WAYLAND_MUTTER)
    list(APPEND LDQ_STREAMER_SOURCES
        src/streamer/wayland_mutter_backend.cpp
        src/streamer/wayland_keeper_backend.cpp
    )
endif()
if(LDQ_ENABLE_WAYLAND_PORTAL)
    list(APPEND LDQ_STREAMER_SOURCES
        src/streamer/wayland_portal_backend.cpp
        src/streamer/wayland_clipboard_sync.cpp
        src/streamer/ext-data-control-v1-protocol.c
    )
endif()

add_executable(ldq-remote-streamer ${LDQ_STREAMER_SOURCES})
target_compile_definitions(ldq-remote-streamer PRIVATE LDQ_HAVE_GIO=1)

if(LDQ_ENABLE_WAYLAND_MUTTER)
    target_compile_definitions(ldq-remote-streamer PRIVATE LDQ_ENABLE_WAYLAND_MUTTER=1)
    # PipeWire SPA macros rely on GNU C statement expressions and compound literals.
    set_source_files_properties(src/streamer/wayland_mutter_backend.cpp PROPERTIES COMPILE_OPTIONS "-Wno-pedantic")
endif()
if(LDQ_ENABLE_WAYLAND_PORTAL)
    target_compile_definitions(ldq-remote-streamer PRIVATE LDQ_ENABLE_WAYLAND_PORTAL=1)
    set_source_files_properties(src/streamer/wayland_portal_backend.cpp PROPERTIES COMPILE_OPTIONS "-Wno-pedantic")
endif()
if(PIPEWIRE_FOUND)
    target_compile_definitions(ldq-remote-streamer PRIVATE LDQ_HAVE_PIPEWIRE=1)
    set_source_files_properties(src/streamer/microphone_sink.cpp PROPERTIES COMPILE_OPTIONS "-Wno-pedantic")
endif()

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
    ${PULSE_INCLUDE_DIRS}
    ${PULSE_SIMPLE_INCLUDE_DIRS}
    ${GIO_INCLUDE_DIRS}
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
    ${PULSE_CFLAGS_OTHER}
    ${PULSE_SIMPLE_CFLAGS_OTHER}
    ${GIO_CFLAGS_OTHER}
)

target_link_libraries(ldq-remote-streamer PRIVATE
    ldq_opus
    Threads::Threads
    ${CMAKE_DL_LIBS}
    ${X11_LIBRARIES}
    ${XEXT_LIBRARIES}
    ${XTST_LIBRARIES}
    ${XDAMAGE_LIBRARIES}
    ${XFIXES_LIBRARIES}
    ${XRANDR_LIBRARIES}
    ${AVCODEC_LIBRARIES}
    ${AVUTIL_LIBRARIES}
    ${SWSCALE_LIBRARIES}
    ${PULSE_LIBRARIES}
    ${PULSE_SIMPLE_LIBRARIES}
    ${GIO_LIBRARIES}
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
    ${PULSE_LIBRARY_DIRS}
    ${PULSE_SIMPLE_LIBRARY_DIRS}
    ${GIO_LIBRARY_DIRS}
)

if(PIPEWIRE_FOUND)
    target_include_directories(ldq-remote-streamer PRIVATE ${PIPEWIRE_INCLUDE_DIRS})
    target_compile_options(ldq-remote-streamer PRIVATE ${PIPEWIRE_CFLAGS_OTHER})
    target_link_libraries(ldq-remote-streamer PRIVATE ${PIPEWIRE_LIBRARIES})
    target_link_directories(ldq-remote-streamer PRIVATE ${PIPEWIRE_LIBRARY_DIRS})
endif()
if(LDQ_ENABLE_WAYLAND_PORTAL)
    target_include_directories(ldq-remote-streamer PRIVATE ${STREAMER_WL_CLIENT_INCLUDE_DIRS})
    target_link_libraries(ldq-remote-streamer PRIVATE ${STREAMER_WL_CLIENT_LIBRARIES})
    target_link_directories(ldq-remote-streamer PRIVATE ${STREAMER_WL_CLIENT_LIBRARY_DIRS})
endif()
set_target_properties(ldq-remote-streamer PROPERTIES
    BUILD_RPATH "$ORIGIN/lib"
    INSTALL_RPATH "$ORIGIN/lib"
)
target_link_options(ldq-remote-streamer PRIVATE "-Wl,--disable-new-dtags")

# Built-in Linux terminal viewer reusing shared libvterm + TerminalBuffer engine.
set(LDQ_TERM_VIEWER_SHARED_DIR ${CMAKE_CURRENT_SOURCE_DIR}/../ldq-term-viewer)
set(LDQ_VTERM_INC_DIR ${LDQ_TERM_VIEWER_SHARED_DIR}/third_party/libvterm/include)
set(LDQ_VTERM_SRC_DIR ${LDQ_TERM_VIEWER_SHARED_DIR}/third_party/libvterm/src)

add_library(ldq_vterm STATIC
    ${LDQ_VTERM_SRC_DIR}/encoding.c
    ${LDQ_VTERM_SRC_DIR}/keyboard.c
    ${LDQ_VTERM_SRC_DIR}/mouse.c
    ${LDQ_VTERM_SRC_DIR}/parser.c
    ${LDQ_VTERM_SRC_DIR}/pen.c
    ${LDQ_VTERM_SRC_DIR}/screen.c
    ${LDQ_VTERM_SRC_DIR}/state.c
    ${LDQ_VTERM_SRC_DIR}/unicode.c
    ${LDQ_VTERM_SRC_DIR}/vterm.c
)
target_include_directories(ldq_vterm PUBLIC ${LDQ_VTERM_INC_DIR} PRIVATE ${LDQ_VTERM_SRC_DIR})

add_executable(ldq-term-viewer
    src/term_viewer/term_viewer_main.cpp
    src/term_viewer/unix_socket_client.cpp
    ${LDQ_TERM_VIEWER_SHARED_DIR}/terminal_buffer.cpp
)

target_include_directories(ldq-term-viewer PRIVATE
    ${CMAKE_CURRENT_SOURCE_DIR}/src/term_viewer
    ${LDQ_TERM_VIEWER_SHARED_DIR}
    ${LDQ_VTERM_INC_DIR}
    ${GTK3_INCLUDE_DIRS}
    ${PANGOCAIRO_INCLUDE_DIRS}
    ${PANGOFT2_INCLUDE_DIRS}
    ${FONTCONFIG_INCLUDE_DIRS}
    ${GIO_INCLUDE_DIRS}
)

target_compile_options(ldq-term-viewer PRIVATE
    -Wall -Wextra -Wno-unused-parameter
    ${GTK3_CFLAGS_OTHER}
    ${PANGOCAIRO_CFLAGS_OTHER}
    ${PANGOFT2_CFLAGS_OTHER}
    ${FONTCONFIG_CFLAGS_OTHER}
    ${GIO_CFLAGS_OTHER}
)

target_link_libraries(ldq-term-viewer PRIVATE
    ldq_vterm
    Threads::Threads
    ${GTK3_LIBRARIES}
    ${PANGOCAIRO_LIBRARIES}
    ${PANGOFT2_LIBRARIES}
    ${FONTCONFIG_LIBRARIES}
    ${GIO_LIBRARIES}
)

target_link_directories(ldq-term-viewer PRIVATE
    ${GTK3_LIBRARY_DIRS}
    ${PANGOCAIRO_LIBRARY_DIRS}
    ${PANGOFT2_LIBRARY_DIRS}
    ${FONTCONFIG_LIBRARY_DIRS}
    ${GIO_LIBRARY_DIRS}
)

# Built-in Linux DirectStream remote viewer aligned with Windows/macOS ldq-remote-viewer.
set(LDQ_VIEWER_SOURCES
    src/viewer/viewer_main.cpp
    src/viewer/video_decoder.cpp
    src/viewer/audio_player.cpp
    src/viewer/microphone_capture.cpp
    src/viewer/direct_stream_client.cpp
    src/viewer/hud_panel.cpp
)

set(LDQ_VIEWER_EXTRA_INC "")
set(LDQ_VIEWER_EXTRA_LIBS "")
set(LDQ_VIEWER_EXTRA_DEFS "")

pkg_check_modules(WAYLAND_CLIENT QUIET wayland-client)
pkg_check_modules(WAYLAND_PROTOCOLS QUIET wayland-protocols)
find_program(WAYLAND_SCANNER_BIN wayland-scanner)
if(WAYLAND_CLIENT_FOUND)
    list(APPEND LDQ_VIEWER_SOURCES
        src/viewer/wlr-layer-shell-unstable-v1-protocol.c
        src/viewer/wlr-layer-shell-unstable-v1-client-protocol.h
        src/viewer/xdg-output-unstable-v1-protocol.c
        src/viewer/xdg-output-unstable-v1-client-protocol.h
        src/viewer/relative-pointer-unstable-v1-protocol.c
        src/viewer/relative-pointer-unstable-v1-client-protocol.h
        src/viewer/xdg-shell-protocol.c
    )
    list(APPEND LDQ_VIEWER_EXTRA_INC ${WAYLAND_CLIENT_INCLUDE_DIRS})
    list(APPEND LDQ_VIEWER_EXTRA_LIBS ${WAYLAND_CLIENT_LIBRARIES})
    list(APPEND LDQ_VIEWER_EXTRA_DEFS LDQ_HAVE_WAYLAND_LAYER_SHELL=1)
endif()
if(WAYLAND_CLIENT_FOUND AND WAYLAND_PROTOCOLS_FOUND AND WAYLAND_SCANNER_BIN)
    pkg_get_variable(WL_PROTO_DIR wayland-protocols pkgdatadir)
    set(KBD_INHIBIT_XML "${WL_PROTO_DIR}/unstable/keyboard-shortcuts-inhibit/keyboard-shortcuts-inhibit-unstable-v1.xml")
    if(EXISTS "${KBD_INHIBIT_XML}")
        set(WL_GEN_DIR "${CMAKE_CURRENT_BINARY_DIR}/wl_gen")
        file(MAKE_DIRECTORY "${WL_GEN_DIR}")
        set(KBD_INHIBIT_H "${WL_GEN_DIR}/keyboard-shortcuts-inhibit-unstable-v1-client-protocol.h")
        set(KBD_INHIBIT_C "${WL_GEN_DIR}/keyboard-shortcuts-inhibit-unstable-v1-protocol.c")
        add_custom_command(
            OUTPUT "${KBD_INHIBIT_H}" "${KBD_INHIBIT_C}"
            COMMAND "${WAYLAND_SCANNER_BIN}" client-header "${KBD_INHIBIT_XML}" "${KBD_INHIBIT_H}"
            COMMAND "${WAYLAND_SCANNER_BIN}" private-code "${KBD_INHIBIT_XML}" "${KBD_INHIBIT_C}"
            DEPENDS "${KBD_INHIBIT_XML}"
            COMMENT "Generating Wayland keyboard-shortcuts-inhibit client protocol"
        )
        list(APPEND LDQ_VIEWER_SOURCES "${KBD_INHIBIT_C}" "${KBD_INHIBIT_H}")
        list(APPEND LDQ_VIEWER_EXTRA_INC "${WL_GEN_DIR}")
        list(APPEND LDQ_VIEWER_EXTRA_DEFS LDQ_HAVE_WAYLAND_SHORTCUTS_INHIBIT=1)
    endif()
endif()

add_executable(ldq-remote-viewer ${LDQ_VIEWER_SOURCES})

target_compile_definitions(ldq-remote-viewer PRIVATE ${LDQ_VIEWER_EXTRA_DEFS})

target_include_directories(ldq-remote-viewer PRIVATE
    ${CMAKE_CURRENT_SOURCE_DIR}/src/viewer
    ${GTK3_INCLUDE_DIRS}
    ${PANGOCAIRO_INCLUDE_DIRS}
    ${AVCODEC_INCLUDE_DIRS}
    ${AVUTIL_INCLUDE_DIRS}
    ${SWSCALE_INCLUDE_DIRS}
    ${SWRESAMPLE_INCLUDE_DIRS}
    ${PULSE_SIMPLE_INCLUDE_DIRS}
    ${LDQ_VIEWER_EXTRA_INC}
)

target_compile_options(ldq-remote-viewer PRIVATE
    -Wall -Wextra -Wno-unused-parameter
    ${GTK3_CFLAGS_OTHER}
    ${PANGOCAIRO_CFLAGS_OTHER}
    ${AVCODEC_CFLAGS_OTHER}
    ${AVUTIL_CFLAGS_OTHER}
    ${SWSCALE_CFLAGS_OTHER}
    ${SWRESAMPLE_CFLAGS_OTHER}
    ${PULSE_SIMPLE_CFLAGS_OTHER}
)

target_link_libraries(ldq-remote-viewer PRIVATE
    ldq_opus
    Threads::Threads
    ${GTK3_LIBRARIES}
    ${PANGOCAIRO_LIBRARIES}
    ${AVCODEC_LIBRARIES}
    ${AVUTIL_LIBRARIES}
    ${SWSCALE_LIBRARIES}
    ${SWRESAMPLE_LIBRARIES}
    ${PULSE_SIMPLE_LIBRARIES}
    ${LDQ_VIEWER_EXTRA_LIBS}
)

target_link_directories(ldq-remote-viewer PRIVATE
    ${GTK3_LIBRARY_DIRS}
    ${PANGOCAIRO_LIBRARY_DIRS}
    ${AVCODEC_LIBRARY_DIRS}
    ${AVUTIL_LIBRARY_DIRS}
    ${SWSCALE_LIBRARY_DIRS}
    ${SWRESAMPLE_LIBRARY_DIRS}
    ${PULSE_SIMPLE_LIBRARY_DIRS}
)
set_target_properties(ldq-remote-viewer PROPERTIES
    BUILD_RPATH "$ORIGIN/lib"
    INSTALL_RPATH "$ORIGIN/lib"
)
target_link_options(ldq-remote-viewer PRIVATE "-Wl,--disable-new-dtags")

# Out-of-process GTK3 privacy curtain/screensaver helper spawned by ldq-remote-streamer.
add_executable(ldq-privacy-curtain
    src/privacy_curtain/privacy_curtain_main.cpp
)

target_include_directories(ldq-privacy-curtain PRIVATE
    ${CMAKE_CURRENT_SOURCE_DIR}/src/common
    ${GTK3_INCLUDE_DIRS}
    ${PANGOCAIRO_INCLUDE_DIRS}
    ${GDK_PIXBUF_INCLUDE_DIRS}
)

target_compile_options(ldq-privacy-curtain PRIVATE
    -Wall -Wextra -Wno-unused-parameter
    ${GTK3_CFLAGS_OTHER}
    ${PANGOCAIRO_CFLAGS_OTHER}
    ${GDK_PIXBUF_CFLAGS_OTHER}
)

target_link_libraries(ldq-privacy-curtain PRIVATE
    Threads::Threads
    ${GTK3_LIBRARIES}
    ${PANGOCAIRO_LIBRARIES}
    ${GDK_PIXBUF_LIBRARIES}
)

target_link_directories(ldq-privacy-curtain PRIVATE
    ${GTK3_LIBRARY_DIRS}
    ${PANGOCAIRO_LIBRARY_DIRS}
    ${GDK_PIXBUF_LIBRARY_DIRS}
)

# Persistent per-user virtual-display & privacy keeper daemon (aligned with Windows ldq-vdd-keeper).
if(LDQ_ENABLE_WAYLAND_MUTTER)
    add_executable(ldq-vdd-keeper
        src/vdd_keeper/vdd_keeper_main.cpp
        src/streamer/wayland_mutter_backend.cpp
        src/streamer/privacy_manager.cpp
    )

    target_compile_definitions(ldq-vdd-keeper PRIVATE LDQ_ENABLE_WAYLAND_MUTTER=1)

    target_include_directories(ldq-vdd-keeper PRIVATE
        ${CMAKE_CURRENT_SOURCE_DIR}/src/common
        ${CMAKE_CURRENT_SOURCE_DIR}/src/streamer
        ${PIPEWIRE_INCLUDE_DIRS}
        ${GIO_INCLUDE_DIRS}
    )

    target_compile_options(ldq-vdd-keeper PRIVATE
        -Wall -Wextra -Wpedantic -Wno-unused-parameter
        ${PIPEWIRE_CFLAGS_OTHER}
        ${GIO_CFLAGS_OTHER}
    )

    target_link_libraries(ldq-vdd-keeper PRIVATE
        Threads::Threads
        ${PIPEWIRE_LIBRARIES}
        ${GIO_LIBRARIES}
    )

    target_link_directories(ldq-vdd-keeper PRIVATE
        ${PIPEWIRE_LIBRARY_DIRS}
        ${GIO_LIBRARY_DIRS}
    )
endif()
