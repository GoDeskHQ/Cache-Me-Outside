# Loadable Cache Me Outside modules, built by the top-level Makefile's `all`
# target as modules/<name>/<name>.so. CMake builds the same shared objects into
# ${CMAKE_BINARY_DIR}/modules/<name>/<name>.so (load them with --loadmodule or
# MODULE LOAD). The Tcl tests look for them under the source tree, so run
# `make -C modules/<name>` as well when testing a CMake build with ./runtest.

function (cmo_add_module name)
    add_library(${name} MODULE ${ARGN})
    target_include_directories(${name} PRIVATE ${CMAKE_CURRENT_SOURCE_DIR}/${name} ${CMAKE_SOURCE_DIR}/src)
    target_compile_options(${name} PRIVATE -W -Wall -Wno-missing-field-initializers -fno-common -g -ggdb -O2)
    target_link_libraries(${name} PRIVATE m)
    set_target_properties(
        ${name}
        PROPERTIES PREFIX ""
                   SUFFIX ".so"
                   C_STANDARD 11
                   C_EXTENSIONS ON
                   LIBRARY_OUTPUT_DIRECTORY ${CMAKE_BINARY_DIR}/modules/${name})
endfunction ()

cmo_add_module(timeseries timeseries/ts.c timeseries/chunk.c timeseries/query.c)
cmo_add_module(array array/array.c)
cmo_add_module(probabilistic probabilistic/module.c probabilistic/cf.c probabilistic/cms.c probabilistic/topk.c
               probabilistic/tdigest.c)
cmo_add_module(vectorset vectorset/vset.c vectorset/vfilter.c)

# Standalone compressor check, as in modules/timeseries/Makefile (does not link the server).
add_executable(timeseries_chunk_test timeseries/chunk_test.c timeseries/chunk.c)
target_include_directories(timeseries_chunk_test PRIVATE ${CMAKE_CURRENT_SOURCE_DIR}/timeseries)
target_link_libraries(timeseries_chunk_test PRIVATE m)
set_target_properties(timeseries_chunk_test PROPERTIES OUTPUT_NAME chunk_test RUNTIME_OUTPUT_DIRECTORY
                                                                             ${CMAKE_BINARY_DIR}/modules/timeseries)
