# A write either replaces a file completely or leaves the old one untouched,
# and never leaves a temporary file behind. File modes are kept private.
#
# Failures are produced through the public API: a text over the size cap, a
# source over the copy cap, and a folder the user cannot write to. A failure
# after the temporary file is complete (just before the final rename) can only
# be injected from inside the package and is covered by its unit tests, not here.
#
# Isolation: each scenario works below its own temporary folder (see
# files-roots.feature). The read-only folder scenarios are skipped for the
# superuser, for whom permission bits mean nothing. Safe to run in parallel.
Feature: Atomic writes and file modes
  As a workbench user
  I want a failed save to leave my previous file intact
  So that I never lose a configuration to a half-written file

  Background:
    Given an empty workbench folder
    And a files service over the standard roots

  Scenario: A successful write leaves only the file
    Given the "workspaces" root holds a folder "d"
    When I write "one" to "d/a.json" in the "workspaces" root
    Then the operation succeeds
    And the folder "d" of the "workspaces" root holds exactly "a.json"

  Scenario: A write refused for size keeps the old content and leaves no temporary file
    Given files are limited to 4 bytes
    And the "workspaces" root holds a file "a.txt" containing "old"
    When I write a text of 5 bytes to "a.txt" in the "workspaces" root
    Then the operation fails with a too large error
    And the "workspaces" root has a file "a.txt" containing "old"
    And the folder "." of the "workspaces" root holds exactly "a.txt"

  Scenario: A write over a folder is refused and the folder is kept
    Given the "workspaces" root holds a file "d/x.txt" containing "x"
    When I write "text" to "d" in the "workspaces" root
    Then the operation fails with a not a regular file error
    And the "workspaces" root has a file "d/x.txt" containing "x"
    And the folder "." of the "workspaces" root holds exactly "d"

  Scenario: A write into a folder the user cannot write to fails cleanly
    Given the "workspaces" root holds a file "locked/x" containing "old"
    And the folder "locked" of the "workspaces" root is read only
    When I write "new" to "locked/x" in the "workspaces" root
    Then the operation fails with a filesystem error
    And the error is a bare sentinel
    And the error message does not mention the workbench folder
    And the "workspaces" root has a file "locked/x" containing "old"
    And the folder "locked" of the "workspaces" root holds exactly "x"

  Scenario: Overwriting keeps the file mode the file already had
    Given the "workspaces" root holds a file "a.txt" containing "old" with mode 0640
    When I write "new" to "a.txt" in the "workspaces" root
    Then the "workspaces" root has a file "a.txt" containing "new"
    And the "workspaces" root has an entry "a.txt" with mode 0640

  Scenario: A new file is created private to the user
    When I write "new" to "a.txt" in the "workspaces" root
    Then the "workspaces" root has an entry "a.txt" with mode 0600

  Scenario: A file written to a missing parent is not created and nothing is left
    Given the "workspaces" root holds a folder "d"
    When I write "x" to "nodir/a.txt" in the "workspaces" root
    Then the operation fails with a path not found error
    And the folder "." of the "workspaces" root holds exactly "d"
