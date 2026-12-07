# Paths from the web view are untrusted. Only canonical, relative,
# slash-separated paths are accepted; anything else is refused with the same
# error and nothing is touched, whichever operation is asked for.
#
# Isolation: each scenario works below its own temporary folder (see
# files-roots.feature) and a secret sits next to the roots in a folder that
# belongs to no root. Safe to run in parallel.
Feature: Path safety
  As a workbench user
  I want paths from the web view checked before they reach the disk
  So that a compromised web view cannot leave the folders it was given

  Background:
    Given an empty workbench folder
    And a files service over the standard roots
    And the outside folder holds a file "secret.txt" containing "top secret"

  Scenario Outline: A hostile path is refused by every operation
    When I attempt every operation on the path hazard "<hazard>" in the "workspaces" root
    Then the operation fails with an invalid path error
    And the outside folder has a file "secret.txt" containing "top secret"
    And the folder "." of the outside folder holds exactly "secret.txt"

    Examples:
      | hazard                             |
      | parent traversal                   |
      | embedded parent traversal          |
      | absolute path to the outside file  |
      | backslash separators               |
      | drive letter                       |
      | control character                  |
      | NUL byte                           |
      | delete character                   |
      | invalid UTF-8                      |
      | doubled slash                      |
      | trailing slash                     |
      | leading dot segment                |
      | inner dot segment                  |
      | empty path                         |
      | name of 256 characters             |
      | path of 1029 bytes                 |
      | 33 levels                          |

  Scenario Outline: Names and paths exactly at the limit are accepted
    When I attempt to "make folder" the path hazard "<hazard>" in the "workspaces" root
    Then the operation succeeds

    Examples:
      | hazard                 |
      | name of 255 characters |
      | 32 levels              |

  Scenario Outline: The root folder itself cannot be changed
    When I attempt to "<operation>" "." in the "workspaces" root
    Then the operation fails with an invalid path error

    Examples:
      | operation   |
      | write       |
      | make folder |
      | remove      |
      | remove tree |
      | rename from |

  Scenario: The root folder can be listed
    Given the "workspaces" root holds a file "a.txt" containing "a"
    When I list "." in the "workspaces" root
    Then the listing is exactly "a.txt"

  Scenario: A refusal names neither the folder nor the file
    Given the "workspaces" root holds a file "secret-name.txt" containing "12345"
    And files are limited to 4 bytes
    When I read "secret-name.txt" from the "workspaces" root
    Then the operation fails with a too large error
    And the error is a bare sentinel
    And the error message does not mention the workbench folder
    And the error message does not contain "secret-name"

  Scenario: A cancelled request changes nothing
    Given the "workspaces" root holds a file "a.txt" containing "a"
    And the caller's request is cancelled
    When I attempt every changing operation on "a.txt" in the "workspaces" root
    Then the operation fails with a cancelled error
    And the folder "." of the "workspaces" root holds exactly "a.txt"
    And the "workspaces" root has a file "a.txt" containing "a"
