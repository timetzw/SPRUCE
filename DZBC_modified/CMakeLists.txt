cmake_minimum_required(VERSION 3.15)
project(SKMPSU)

include_directories(common)
include_directories(offlineGen)
include_directories(shuffle)
include_directories(mpsu)

file(GLOB_RECURSE SRCS
    common/*.cpp
    offlineGen/*.cpp
    shuffle/*.cpp
    mpsu/*.cpp
)

add_executable(main ${SRCS})

find_package(volePSI REQUIRED HINTS "./libvolepsi")

set(CMAKE_BUILD_TYPE Release)

target_compile_options(main PUBLIC $<$<COMPILE_LANGUAGE:CXX>:-std=c++17> -lpthread -O3)
target_link_libraries(main visa::volePSI)

# GCC >= 13 no longer includes these standard headers transitively; the pinned
# 2023-era libOTe/macoro headers rely on that (see compat/cxx-wrapper).
if(CMAKE_CXX_COMPILER_ID STREQUAL "GNU" AND CMAKE_CXX_COMPILER_VERSION VERSION_GREATER_EQUAL 13)
    foreach(h cstdint utility stdexcept limits cstring string memory array algorithm)
        target_compile_options(main PRIVATE "SHELL:-include ${h}")
    endforeach()
endif()


