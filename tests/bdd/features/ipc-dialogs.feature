# The renderer's native dialogs (dialog:create) answer with grants, never with
# paths: an opaque single-use token and the base name. A save dialog's grant is
# written through grant:write. The page cannot choose the start folder, and a
# request with a field or option the layer does not know is refused before any
# dialog is shown.
#
# The native dialog is a scripted stand-in picking in a folder outside every
# root. Isolation: each scenario works in its own temporary workbench folder.
# Scenarios are parallel-safe.
Feature: Native dialogs behind the IPC layer
  As a workbench user
  I want to pick and save files through the app's dialogs
  So that the app reaches exactly what I chose and the page never sees my folders

  Background:
    Given an empty workbench folder
    And a files service over the standard roots
    And the outside folder holds a file "key.pem" containing "PRIVATE"
    And the ipc layer over the files service

  Scenario: Picking a file answers one grant on the request's own channel
    Given the user will pick the outside file "key.pem"
    When the main window sends "dialog:create" with the payload {"id":"d1","title":"Select key","properties":["showHiddenFiles","openFile"]}
    Then the call succeeds
    And the caller receives 1 grant on "dialog:d1" named "key.pem"
    And the grants reveal only a base name and an opaque token
    And the dialog shown was an open dialog

  Scenario: A folder request with files and folders together is one folder dialog
    Given the outside folder holds a folder "WorkspaceToImport"
    And the user will pick the outside folder "WorkspaceToImport"
    When the main window sends "dialog:create" with the payload {"id":"d2","title":"Import","properties":["openFile","openDirectory","multiSelections","showHiddenFiles"]}
    Then the caller receives 1 grant on "dialog:d2" named "WorkspaceToImport"
    And the dialog shown was a folder dialog

  Scenario: Cancelling answers an empty list
    Given the user will cancel the dialog
    When the main window sends "dialog:create" with the payload {"id":"d3","title":"Select","properties":["openFile"]}
    Then the call succeeds
    And the caller receives 0 grants on "dialog:d3" named ""

  Scenario: A dialog that cannot be shown reads as cancelled
    Given the dialog cannot be shown
    When the main window sends "dialog:create" with the payload {"id":"d4","title":"Select","properties":["openFile"]}
    Then the caller receives 0 grants on "dialog:d4" named ""

  Scenario: A save dialog suggests only the last component of the given path
    Given the user will pick the outside file "export.csv"
    When the main window sends "dialog:create" with the payload {"id":"d5","title":"Save CSV file","type":"showSaveDialog","properties":["createDirectory"],"defaultPath":"/home/someone/Documents/export.csv","filters":[{"name":"CSV","extensions":["csv"]},{"name":"All files","extensions":["*"]}]}
    Then the caller receives 1 grant on "dialog:d5" named "export.csv"
    And the dialog shown was a save dialog suggesting "export.csv" with the filters "CSV"

  Scenario: A save grant is written through grant:write as text, once
    Given the user will pick the outside file "description.cql"
    And the main window sends "dialog:create" with the payload {"id":"d6","title":"Save","type":"showSaveDialog","defaultPath":"description.cql"}
    And the caller receives 1 grant on "dialog:d6" named "description.cql"
    When the main window invokes "grant:write" with the token of the first grant and the text "CREATE TABLE t (k int PRIMARY KEY);"
    Then the call succeeds
    And the outside file "description.cql" holds "CREATE TABLE t (k int PRIMARY KEY);"
    When the main window invokes "grant:write" with the token of the first grant and the text "again"
    Then the call is refused
    And the outside file "description.cql" holds "CREATE TABLE t (k int PRIMARY KEY);"

  Scenario: A save grant is written as bytes when the content is base64
    Given the user will pick the outside file "export.bin"
    And the main window sends "dialog:create" with the payload {"id":"d7","title":"Save","type":"showSaveDialog"}
    And the caller receives 1 grant on "dialog:d7" named "export.bin"
    When the main window invokes "grant:write" with the token of the first grant and the base64 "AAEC/w=="
    Then the call succeeds
    And the outside file "export.bin" holds the bytes 0, 1, 2, 255

  Scenario: Content that is not base64 is refused and the grant stays usable
    Given the user will pick the outside file "export.bin"
    And the main window sends "dialog:create" with the payload {"id":"d8","title":"Save","type":"showSaveDialog"}
    And the caller receives 1 grant on "dialog:d8" named "export.bin"
    When the main window invokes "grant:write" with the token of the first grant and the base64 "not base64!"
    Then the call is refused as an invalid payload
    When the main window invokes "grant:write" with the token of the first grant and the text "ok"
    Then the call succeeds

  Scenario: An open grant cannot be used to write
    Given the user will pick the outside file "key.pem"
    And the main window sends "dialog:create" with the payload {"id":"d9","title":"Select","properties":["openFile"]}
    And the caller receives 1 grant on "dialog:d9" named "key.pem"
    When the main window invokes "grant:write" with the token of the first grant and the text "overwritten"
    Then the call is refused
    And the outside file "key.pem" holds "PRIVATE"

  Scenario: A token the layer never issued is refused
    When the main window invokes "grant:write" with the payload {"token":"0000000000000000000000000000000000000000000000000000000000000000","text":"x"}
    Then the call is refused

  Scenario Outline: A request with something the layer does not know shows no dialog
    When the main window sends "dialog:create" with the payload <payload>
    Then the call is refused
    And no dialog was shown

    Examples:
      | payload                                                                |
      | {"id":"d1","title":"x","defaultPath":"/etc","startFolder":"/etc"}      |
      | {"id":"d1","title":"x","properties":["openFile","dontKnow"]}           |
      | {"id":"d1","title":"x","type":"showMessageBox"}                        |
      | {"id":"../x","title":"x"}                                              |
      | {"id":"","title":"x"}                                                  |
      | {"title":"x"}                                                          |
      | {"id":"d1","title":7}                                                  |
      | {"id":"d1","properties":"openFile"}                                    |
      | {"id":"d1","filters":[{"name":"x","extensions":["a"],"path":"/"}]}     |

  Scenario Outline: Only the main window may use dialogs and grants
    When the intro window <verb> "<channel>" with the payload <payload>
    Then the call is refused for this window
    And no dialog was shown

    Examples:
      | verb    | channel       | payload                                                                 |
      | sends   | dialog:create | {"id":"d1","title":"x"}                                                 |
      | invokes | grant:write   | {"token":"0000000000000000000000000000000000000000000000000000000000000000","text":"x"} |
      | invokes | grant:stat    | {"token":"0000000000000000000000000000000000000000000000000000000000000000"} |

  Scenario: A dialog request that is too large is refused
    When the main window sends "dialog:create" with a payload of 9000 bytes
    Then the call is refused as too large
    And no dialog was shown

  Scenario: The size of a picked file is read without using its grant up
    Given the user will pick the outside file "key.pem"
    And the main window sends "dialog:create" with the payload {"id":"d9","title":"Select","properties":["openFile"]}
    And the caller receives 1 grant on "dialog:d9" named "key.pem"
    When the main window invokes "grant:stat" with the token of the first grant
    Then the returned value is {"name":"key.pem","size":7}
    When the main window invokes "grant:stat" with the token of the first grant
    Then the returned value is {"name":"key.pem","size":7}

  Scenario: A token the layer did not give is refused
    When the main window invokes "grant:stat" with the token "0000000000000000000000000000000000000000000000000000000000000000"
    Then the call is refused

  Scenario: A save grant cannot be used to learn about a file
    Given the user will pick the outside file "export.csv"
    And the main window sends "dialog:create" with the payload {"id":"d10","title":"Save","type":"showSaveDialog"}
    And the caller receives 1 grant on "dialog:d10" named "export.csv"
    When the main window invokes "grant:stat" with the token of the first grant
    Then the call is refused

  Scenario: A payload with anything but a token is refused
    When the main window invokes "grant:stat" with the payload {"token":"x","path":"/etc/passwd"}
    Then the call is refused as an invalid payload
