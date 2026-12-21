cmake_minimum_required(VERSION 3.22)
project(rime_jni LANGUAGES CXX)

set(CMAKE_CXX_STANDARD 17)
set(CMAKE_CXX_STANDARD_REQUIRED ON)

if(NOT DEFINED RIME_INSTALL_DIR)
  message(FATAL_ERROR "RIME_INSTALL_DIR must point to the static librime install prefix")
endif()

add_library(rime_jni SHARED rime_jni.cpp)

target_include_directories(rime_jni PRIVATE "${RIME_INSTALL_DIR}/include")

# Use --whole-archive on librime.a so module registration static constructors are retained
# even with --gc-sections enabled.
target_link_libraries(rime_jni PRIVATE
  "-Wl,--whole-archive"
  "${RIME_INSTALL_DIR}/lib/librime.a"
  "-Wl,--no-whole-archive"
  "${RIME_INSTALL_DIR}/lib/libyaml-cpp.a"
  "${RIME_INSTALL_DIR}/lib/libleveldb.a"
  "${RIME_INSTALL_DIR}/lib/libopencc.a"
  "${RIME_INSTALL_DIR}/lib/libmarisa.a"
  log
  dl
  z
)

target_compile_options(rime_jni PRIVATE -O2 -DNDEBUG -ffunction-sections -fdata-sections -fvisibility=hidden)
target_link_options(rime_jni PRIVATE "-Wl,-z,max-page-size=16384" "-Wl,--gc-sections" "-Wl,--exclude-libs,ALL")
