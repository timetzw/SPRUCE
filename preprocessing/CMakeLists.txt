cmake_minimum_required(VERSION 3.15)
project(SprucePreprocessingOLE CXX)

set(CMAKE_CXX_STANDARD 20)
set(CMAKE_CXX_STANDARD_REQUIRED ON)
if(NOT CMAKE_BUILD_TYPE)
    set(CMAKE_BUILD_TYPE Release)
endif()

# LIBOTE_PREFIX may point at any libOTe install with Silent OT enabled;
# by default the one produced by ./build_dependencies.sh is used.
set(LIBOTE_PREFIX "${CMAKE_CURRENT_SOURCE_DIR}/libvolepsi" CACHE PATH "libOTe install prefix")
list(PREPEND CMAKE_PREFIX_PATH "${LIBOTE_PREFIX}")
find_package(libOTe REQUIRED HINTS "${LIBOTE_PREFIX}")

# One binary per prime: SPRUCE uses p = 31; p = 251 is for comparison.
add_executable(spruce_prep src/spruce_prep.cpp)
target_compile_definitions(spruce_prep PRIVATE SPRUCE_PRIME=31)
add_executable(spruce_prep_p251 src/spruce_prep.cpp)
target_compile_definitions(spruce_prep_p251 PRIVATE SPRUCE_PRIME=251)
foreach(t spruce_prep spruce_prep_p251)
    target_compile_options(${t} PRIVATE -O3)
    target_link_libraries(${t} oc::libOTe)
endforeach()
