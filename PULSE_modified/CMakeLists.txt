# cmake_minimum_required(VERSION 3.15)
# project(MPSU)

# include_directories(common)
# include_directories(lowMC)
# include_directories(circuit)
# include_directories(shuffle)
# include_directories(mpso)

# file(GLOB_RECURSE SRCS
#     common/*.cpp
#     lowMC/*.cpp
#     circuit/*.cpp
#     shuffle/*.cpp
#     mpso/*.cpp
# )

# add_executable(main ${SRCS})

# find_package(volePSI REQUIRED HINTS "./libvolepsi")

# set(CMAKE_BUILD_TYPE Release)

# target_compile_options(main PUBLIC $<$<COMPILE_LANGUAGE:CXX>:-std=c++17> -lpthread -O3)
# target_link_libraries(main visa::volePSI)

# # for test
# add_executable(testBeaver test/Beaver_test.cpp common/util.cpp circuit/Circuit.cpp)
# target_compile_options(testBeaver PUBLIC $<$<COMPILE_LANGUAGE:CXX>:-std=c++17> -lpthread -O3)
# target_link_libraries(testBeaver visa::volePSI)

cmake_minimum_required(VERSION 3.15)
project(MPSU)

# Include directories
include_directories(pmpsu)
# Include ecc library directory
include_directories(${CMAKE_SOURCE_DIR}/libecelgamal/include)
link_directories(${CMAKE_SOURCE_DIR}/libecelgamal/lib)


# Source files
file(GLOB_RECURSE SRCS
    pmpsu/*.cpp
)

# Add the main executable
add_executable(main ${SRCS})

# Find the volePSI package
find_package(volePSI REQUIRED HINTS "./libvolepsi")
find_package(OpenSSL REQUIRED)
find_package(OpenMP REQUIRED)

# Set the build type
set(CMAKE_BUILD_TYPE Release)

# Compile options
target_compile_options(main PUBLIC $<$<COMPILE_LANGUAGE:CXX>:-std=c++17> -lpthread -O3)
target_link_libraries(main visa::volePSI ECElGamal OpenSSL::Crypto OpenMP::OpenMP_CXX pthread dl)
