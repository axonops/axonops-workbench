# Links and special files must never take the service outside a root or hang
# it. A link met in the middle of a path is refused outright; a link as the
# last component is never followed (it can be described and removed, nothing
# else). Named pipes are never read.
#
# Isolation: each scenario works below its own temporary folder (see
# files-roots.feature). The "outside" folder belongs to no root. Links need
# Unix semantics; the named pipe scenarios are skipped where pipes do not
# exist, and the read-only folder scenarios (see files-atomic-writes.feature)
# are skipped for the superuser.
Feature: Symbolic links and special files
  As a workbench user
  I want links inside a workspace to be unable to reach other folders
  So that an imported workspace cannot read or overwrite my other files

  Background:
    Given an empty workbench folder
    And a files service over the standard roots
    And the outside folder holds a file "secret.txt" containing "top secret"

  Scenario Outline: A link to a folder outside the root cannot be used to leave it
    Given the "workspaces" root holds a link "link" pointing at the outside folder
    And the "workspaces" root holds a file "in.txt" containing "in"
    When I attempt to "<operation>" "<path>" in the "workspaces" root
    Then the operation fails with an invalid path error
    And the outside folder has a file "secret.txt" containing "top secret"
    And the folder "." of the outside folder holds exactly "secret.txt"

    Examples:
      | operation   | path               |
      | read text   | link/secret.txt    |
      | write       | link/secret.txt    |
      | write       | link/new.txt       |
      | append      | link/secret.txt    |
      | make folder | link/sub           |
      | remove      | link/secret.txt    |
      | remove tree | link/secret.txt    |
      | copy from   | link/secret.txt    |
      | copy to     | link/copied.txt    |
      | rename to   | link/moved.txt     |
      | stat        | link/secret.txt    |

  Scenario: Listing a link to an outside folder is refused, not followed
    Given the "workspaces" root holds a link "link" pointing at the outside folder
    When I list "link" in the "workspaces" root
    Then the operation fails with a not a regular file error

  Scenario Outline: A link as the last component is never followed
    Given the "workspaces" root holds a link "to-outside" pointing at the outside file "secret.txt"
    When I attempt to "<operation>" "to-outside" in the "workspaces" root
    Then the operation fails with a not a regular file error
    And the outside folder has a file "secret.txt" containing "top secret"
    And the folder "." of the "workspaces" root holds exactly "to-outside"

    Examples:
      | operation  |
      | read text  |
      | read bytes |
      | write      |
      | append     |
      | copy from  |

  Scenario: A link is described as a link
    Given the "workspaces" root holds a link "to-outside" pointing at the outside file "secret.txt"
    When I stat "to-outside" in the "workspaces" root
    Then the path is described as a link named "to-outside"

  Scenario: Removing a link removes the link, not what it points at
    Given the "workspaces" root holds a link "to-outside" pointing at the outside file "secret.txt"
    When I remove "to-outside" from the "workspaces" root
    Then the operation succeeds
    And the "workspaces" root has no entry "to-outside"
    And the outside folder has a file "secret.txt" containing "top secret"

  Scenario: A tree removal deletes a link inside the tree without following it
    Given the "workspaces" root holds a file "tree/a.txt" containing "a"
    And the "workspaces" root holds a link "tree/out" pointing at the outside folder
    When I remove the tree "tree" from the "workspaces" root
    Then the operation succeeds
    And the "workspaces" root has no entry "tree"
    And the outside folder has a file "secret.txt" containing "top secret"

  Scenario: Copying a tree that contains a link fails and leaves no partial copy
    Given the "workspaces" root holds a file "src/a.txt" containing "a"
    And the "workspaces" root holds a file "src/sub/b.txt" containing "b"
    And the "workspaces" root holds a link "src/sub/leak" pointing at the outside file "secret.txt"
    When I copy "src" to "dst" in the "workspaces" root
    Then the operation fails with a not a regular file error
    And the "workspaces" root has no entry "dst"

  Scenario Outline: A named pipe is never read, written or copied, and never blocks
    Given the "workspaces" root holds a named pipe "pipe"
    When I attempt to "<operation>" "pipe" in the "workspaces" root
    Then the operation fails with a not a regular file error

    Examples:
      | operation  |
      | read text  |
      | read bytes |
      | write      |
      | append     |
      | copy from  |

  Scenario: A named pipe is described as a special file
    Given the "workspaces" root holds a named pipe "pipe"
    When I stat "pipe" in the "workspaces" root
    Then the path is described as a special file named "pipe"
