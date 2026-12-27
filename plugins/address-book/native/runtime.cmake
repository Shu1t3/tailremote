# Included exclusively by builds opting into the address book. Keep upstream
# builds independent of both Go and the plugin source tree.
function(tr_address_book_runtime host_target)
  find_program(TR_BOOK_GO go REQUIRED)
  set(dest "$<TARGET_FILE_DIR:${host_target}>")
  if(WIN32)
    set(library trbook.dll)
    # The elevated registration dialog must not allocate a console. Keep the
    # console build for commands that read a PIN from the terminal.
    add_custom_target(trbook_settings
      COMMAND "${CMAKE_COMMAND}" -E make_directory "${dest}"
      COMMAND "${TR_BOOK_GO}" build -mod=readonly -trimpath -ldflags=-H=windowsgui
              -o "${dest}/trbook-settings.exe" ./admin
      WORKING_DIRECTORY "${CMAKE_CURRENT_FUNCTION_LIST_DIR}"
      VERBATIM)
    add_dependencies(${host_target} trbook_settings)
  else()
    set(library libtrbook.so)
  endif()
  add_custom_target(trbook_runtime
    COMMAND "${CMAKE_COMMAND}" -E make_directory "${dest}"
    COMMAND "${CMAKE_COMMAND}" -E env CGO_ENABLED=1
            "${TR_BOOK_GO}" build -mod=readonly -trimpath -buildmode=c-shared -o "${dest}/${library}" ./bridge
    COMMAND "${TR_BOOK_GO}" build -mod=readonly -trimpath -o "${dest}/trbook-admin${CMAKE_EXECUTABLE_SUFFIX}" ./admin
    COMMAND "${TR_BOOK_GO}" build -mod=readonly -trimpath -o "${dest}/trbook-update${CMAKE_EXECUTABLE_SUFFIX}" ./update
    WORKING_DIRECTORY "${CMAKE_CURRENT_FUNCTION_LIST_DIR}"
    COMMENT "Building address book runtime and local administration tool"
    VERBATIM)
  add_dependencies(${host_target} trbook_runtime)
endfunction()
