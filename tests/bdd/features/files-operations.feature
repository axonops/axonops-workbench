# Everyday file and folder operations inside a read-write root: read, write,
# append, list, stat, mkdir, remove, rename and copy.
#
# Isolation: each scenario works below its own temporary folder (see
# files-roots.feature). Safe to run in parallel.
Feature: File and folder operations
  As a workbench user
  I want to read and change the files of my workspaces
  So that the app can keep my workspace data without direct disk access

  Background:
    Given an empty workbench folder
    And a files service over the standard roots

  Scenario: A written file can be read back and is private to the user
    Given the "workspaces" root holds a folder "w1"
    When I write "hello" to "w1/connections.json" in the "workspaces" root
    And I read "w1/connections.json" from the "workspaces" root
    Then the operation succeeds
    And the text read is "hello"
    And the "workspaces" root has an entry "w1/connections.json" with mode 0600

  Scenario: Writing into a folder that does not exist is not found
    Given the "workspaces" root holds a folder "other"
    When I write "hello" to "w1/connections.json" in the "workspaces" root
    Then the operation fails with a path not found error
    And the "workspaces" root has no entry "w1"

  Scenario: Writing replaces the previous content completely
    Given the "workspaces" root holds a file "a.txt" containing "a much longer old text"
    When I write "new" to "a.txt" in the "workspaces" root
    Then the "workspaces" root has a file "a.txt" containing "new"

  Scenario: Reading a missing file is not found
    Given the "workspaces" root holds a folder "d"
    When I read "d/missing.txt" from the "workspaces" root
    Then the operation fails with a path not found error

  Scenario: Reading a folder as a file is refused
    Given the "workspaces" root holds a file "d/x.txt" containing "x"
    When I read "d" from the "workspaces" root
    Then the operation fails with a not a regular file error

  Scenario: Appending creates a private file and then extends it
    Given the "workspaces" root holds a folder "d"
    When I append "one" to "d/log.txt" in the "workspaces" root
    And I append "two" to "d/log.txt" in the "workspaces" root
    Then the operation succeeds
    And the "workspaces" root has a file "d/log.txt" containing "onetwo"
    And the "workspaces" root has an entry "d/log.txt" with mode 0600

  Scenario: Appending to a folder is refused
    Given the "workspaces" root holds a folder "d"
    When I append "x" to "d" in the "workspaces" root
    Then the operation fails with a not a regular file error

  Scenario: A listing is sorted by name and describes each entry
    Given the "workspaces" root holds a file "b.txt" containing "bb"
    And the "workspaces" root holds a file "a/x" containing "x"
    And the "workspaces" root holds a file "c.txt" containing "c"
    When I list "." in the "workspaces" root
    Then the listing is exactly "a, b.txt, c.txt"
    And the listing shows "a" as a folder
    And the listing shows "b.txt" as a file of 2 bytes

  Scenario: Listing an empty folder gives an empty listing
    Given the "workspaces" root holds a folder "empty"
    When I list "empty" in the "workspaces" root
    Then the operation succeeds
    And the listing is exactly ""

  Scenario: Listing a file or a missing folder fails
    Given the "workspaces" root holds a file "b.txt" containing "b"
    When I list "b.txt" in the "workspaces" root
    Then the operation fails with a not a regular file error
    When I list "nope" in the "workspaces" root
    Then the operation fails with a path not found error

  Scenario: Stat describes a file
    Given the "workspaces" root holds a file "a/b.txt" containing "hello"
    When I stat "a/b.txt" in the "workspaces" root
    Then the path is described as a file named "b.txt" of 5 bytes

  Scenario: Exists tells present from absent without failing
    Given the "workspaces" root holds a file "a/b.txt" containing "hello"
    When I ask whether "a/b.txt" exists in the "workspaces" root
    Then the path exists
    When I ask whether "a/none.txt" exists in the "workspaces" root
    Then the operation succeeds
    And the path does not exist

  Scenario: A folder and its missing parents are created, twice without error
    When I make the folder "w/c/snapshots" in the "workspaces" root
    And I make the folder "w/c/snapshots" in the "workspaces" root
    Then the operation succeeds
    And the "workspaces" root has an entry "w/c" with mode 0700
    And the "workspaces" root has an entry "w/c/snapshots" with mode 0700

  Scenario: A folder cannot be created below a file
    Given the "workspaces" root holds a file "f.txt" containing "f"
    When I make the folder "f.txt/sub" in the "workspaces" root
    Then the operation fails with a not a regular file error

  Scenario: A file is removed once, then it is gone
    Given the "workspaces" root holds a file "f.txt" containing "f"
    When I remove "f.txt" from the "workspaces" root
    Then the operation succeeds
    And the "workspaces" root has no entry "f.txt"
    When I remove "f.txt" from the "workspaces" root
    Then the operation fails with a path not found error

  Scenario: A folder that is not empty is not removed by a plain remove
    Given the "workspaces" root holds a file "w/c/info.json" containing "{}"
    When I remove "w" from the "workspaces" root
    Then the operation fails with an already exists error
    And the "workspaces" root has a file "w/c/info.json" containing "{}"

  Scenario: A tree removal deletes a folder with everything in it
    Given the "workspaces" root holds a file "w/c/info.json" containing "{}"
    When I remove the tree "w" from the "workspaces" root
    Then the operation succeeds
    And the "workspaces" root has no entry "w"

  Scenario: A tree removal of a missing path is not found
    Given the "workspaces" root holds a folder "d"
    When I remove the tree "ghost" from the "workspaces" root
    Then the operation fails with a path not found error

  Scenario: A file is renamed and the old name disappears
    Given the "workspaces" root holds a file "one" containing "1"
    When I rename "one" to "uno" in the "workspaces" root
    Then the operation succeeds
    And the "workspaces" root has a file "uno" containing "1"
    And the "workspaces" root has no entry "one"

  Scenario: Renaming onto an existing file is refused and changes nothing
    Given the "workspaces" root holds a file "one" containing "1"
    And the "workspaces" root holds a file "two" containing "2"
    When I rename "one" to "two" in the "workspaces" root
    Then the operation fails with an already exists error
    And the "workspaces" root has a file "one" containing "1"
    And the "workspaces" root has a file "two" containing "2"

  Scenario Outline: Renaming that cannot work is refused
    Given the "workspaces" root holds a file "w/c/a.txt" containing "a"
    When I rename "<from>" to "<to>" in the "workspaces" root
    Then the operation fails with <error>

    Examples:
      | from  | to          | error                  |
      | ghost | other       | a path not found error |
      | w     | w/c/inside  | an invalid path error  |
      | w     | w           | an already exists error|

  Scenario: A folder tree is copied with private modes
    Given the "workspaces" root holds a file "src/a.txt" containing "a"
    And the "workspaces" root holds a file "src/sub/b.txt" containing "b"
    When I copy "src" to "dst" in the "workspaces" root
    Then the operation succeeds
    And the "workspaces" root has a file "dst/sub/b.txt" containing "b"
    And the "workspaces" root has a file "src/sub/b.txt" containing "b"
    And the "workspaces" root has an entry "dst/a.txt" with mode 0600
    And the "workspaces" root has an entry "dst/sub" with mode 0700

  Scenario: A single file is copied
    Given the "workspaces" root holds a file "src/a.txt" containing "a"
    When I copy "src/a.txt" to "single.txt" in the "workspaces" root
    Then the "workspaces" root has a file "single.txt" containing "a"

  Scenario Outline: Copying that cannot work is refused
    Given the "workspaces" root holds a file "src/a.txt" containing "a"
    And the "workspaces" root holds a file "dst/old.txt" containing "old"
    When I copy "<from>" to "<to>" in the "workspaces" root
    Then the operation fails with <error>
    And the "workspaces" root has a file "dst/old.txt" containing "old"

    Examples:
      | from  | to        | error                   |
      | src   | dst       | an already exists error |
      | src   | src/in    | an invalid path error   |
      | src   | src       | an invalid path error   |
      | ghost | elsewhere | a path not found error  |
