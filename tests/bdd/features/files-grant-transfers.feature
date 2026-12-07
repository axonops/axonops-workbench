# Moving data between the roots and the files the user picked: saving a file,
# importing and exporting a single file, and importing and exporting a folder
# tree. Every transfer spends the grant, never overwrites anything the user did
# not agree to replace, and leaves nothing half-done on failure.
#
# Isolation: each scenario works below its own temporary folder (see
# files-roots.feature); the user's picks come from a scripted dialog and refer
# to a folder that belongs to no root. Safe to run in parallel.
Feature: Importing and exporting through grants
  As a workbench user
  I want to import and export my files with the native dialogs
  So that the app can exchange data with the rest of my computer safely

  Background:
    Given an empty workbench folder
    And a files service over the standard roots

  Scenario: Saving through a grant writes a private file once
    Given the user will pick the outside file "export.json"
    And I choose where to save a file
    When I write "{}" to the granted file
    Then the operation succeeds
    And the outside folder has a file "export.json" containing "{}"
    And the outside folder has an entry "export.json" with mode 0600
    When I write "again" to the granted file
    Then the operation fails with an invalid grant error
    And the outside folder has a file "export.json" containing "{}"

  Scenario: Saving to a file the user confirmed replaces it
    Given the outside folder holds a file "export.json" containing "old"
    And the user will pick the outside file "export.json"
    And I choose where to save a file
    When I write "[]" to the granted file
    Then the outside folder has a file "export.json" containing "[]"

  Scenario: Saving over a file that appeared after the pick is refused
    Given the user will pick the outside file "export.json"
    And I choose where to save a file
    And the outside folder gains a file "export.json" containing "theirs" after the pick
    When I write "mine" to the granted file
    Then the operation fails with an already exists error
    And the outside folder has a file "export.json" containing "theirs"
    And the folder "." of the outside folder holds exactly "export.json"

  Scenario: Saving more than the size cap keeps the old file and leaves no temporary file
    Given files are limited to 8 bytes
    And the outside folder holds a file "export.json" containing "old"
    And the user will pick the outside file "export.json"
    And I choose where to save a file
    When I write a text of 9 bytes to the granted file
    Then the operation fails with a too large error
    And the outside folder has a file "export.json" containing "old"
    And the folder "." of the outside folder holds exactly "export.json"

  Scenario: Importing a picked file copies it into a root
    Given the outside folder holds a file "bundle.zip" containing "zipdata"
    And the "workspaces" root holds a folder "w"
    And the user will pick the outside file "bundle.zip"
    And I choose to open a file
    When I import the granted file into "w/bundle.zip" in the "workspaces" root
    Then the operation succeeds
    And the "workspaces" root has a file "w/bundle.zip" containing "zipdata"
    And the outside folder has a file "bundle.zip" containing "zipdata"
    When I import the granted file into "w/again.zip" in the "workspaces" root
    Then the operation fails with an invalid grant error
    And the "workspaces" root has no entry "w/again.zip"

  Scenario: Importing a picked file replaces an existing file in the root
    Given the outside folder holds a file "bundle.zip" containing "new"
    And the "workspaces" root holds a file "bundle.zip" containing "old"
    And the user will pick the outside file "bundle.zip"
    And I choose to open a file
    When I import the granted file into "bundle.zip" in the "workspaces" root
    Then the "workspaces" root has a file "bundle.zip" containing "new"
    And the folder "." of the "workspaces" root holds exactly "bundle.zip"

  Scenario: An import over the copy cap keeps the existing file and leaves no temporary file
    Given copies are limited to 4 bytes
    And the outside folder holds a file "big.bin" containing "123456"
    And the "workspaces" root holds a file "keep.txt" containing "keep"
    And the user will pick the outside file "big.bin"
    And I choose to open a file
    When I import the granted file into "keep.txt" in the "workspaces" root
    Then the operation fails with a too large error
    And the "workspaces" root has a file "keep.txt" containing "keep"
    And the folder "." of the "workspaces" root holds exactly "keep.txt"

  Scenario: Exporting a file from a root saves a copy where the user chose
    Given the "workspaces" root holds a file "w/bundle.zip" containing "zipdata"
    And the user will pick the outside file "out.zip"
    And I choose where to save a file
    When I export "w/bundle.zip" from the "workspaces" root to the granted file
    Then the operation succeeds
    And the outside folder has a file "out.zip" containing "zipdata"
    And the "workspaces" root has a file "w/bundle.zip" containing "zipdata"
    When I export "w/bundle.zip" from the "workspaces" root to the granted file
    Then the operation fails with an invalid grant error

  Scenario: Exporting a folder is not possible as a single file
    Given the "workspaces" root holds a file "w/a.txt" containing "a"
    And the user will pick the outside file "out.zip"
    And I choose where to save a file
    When I export "w" from the "workspaces" root to the granted file
    Then the operation fails with a not a regular file error
    And the outside folder has no entry "out.zip"

  Scenario: Importing a picked folder copies the whole tree into a new folder
    Given the outside folder holds a file "WorkspaceToImport/connections.json" containing "[]"
    And the outside folder holds a file "WorkspaceToImport/c1/info.json" containing "{}"
    And the user will pick the outside folder "WorkspaceToImport"
    And I choose a folder
    When I import the granted folder into "imported" in the "workspaces" root
    Then the operation succeeds
    And the "workspaces" root has a file "imported/c1/info.json" containing "{}"
    And the "workspaces" root has a file "imported/connections.json" containing "[]"
    And the "workspaces" root has an entry "imported/c1" with mode 0700
    When I import the granted folder into "imported2" in the "workspaces" root
    Then the operation fails with an invalid grant error

  Scenario: Importing a folder onto an existing folder is refused and the existing one is intact
    Given the outside folder holds a file "tree/a.txt" containing "new"
    And the "workspaces" root holds a file "imported/a.txt" containing "old"
    And the user will pick the outside folder "tree"
    And I choose a folder
    When I import the granted folder into "imported" in the "workspaces" root
    Then the operation fails with an already exists error
    And the "workspaces" root has a file "imported/a.txt" containing "old"

  Scenario: Importing a folder that contains a link fails and leaves nothing behind
    Given the outside folder holds a file "secret.txt" containing "top secret"
    And the outside folder holds a file "tree/a.txt" containing "a"
    And the outside folder holds a link "tree/leak" pointing at the outside file "secret.txt"
    And the user will pick the outside folder "tree"
    And I choose a folder
    When I import the granted folder into "t" in the "workspaces" root
    Then the operation fails with a not a regular file error
    And the "workspaces" root has no entry "t"

  Scenario: A folder cannot be imported into the flat internalData root
    Given the outside folder holds a file "tree/a.blob" containing "a"
    And the user will pick the outside folder "tree"
    And I choose a folder
    When I import the granted folder into "x.blob" in the "internalData" root
    Then the operation fails with an invalid path error

  Scenario: Exporting a tree copies it into the folder the user chose
    Given the "workspaces" root holds a file "imported/c1/info.json" containing "{}"
    And the outside folder holds a folder "exports"
    And the user will pick the outside folder "exports"
    And I choose a folder
    When I export "imported" from the "workspaces" root into the granted folder as "snapshot-1"
    Then the operation succeeds
    And the outside folder has a file "exports/snapshot-1/c1/info.json" containing "{}"
    When I export "imported" from the "workspaces" root into the granted folder as "snapshot-2"
    Then the operation fails with an invalid grant error
    And the outside folder has no entry "exports/snapshot-2"

  Scenario: Exporting a tree onto an existing name is refused and the existing one is intact
    Given the "workspaces" root holds a file "imported/a.txt" containing "new"
    And the outside folder holds a file "exports/snapshot-1/a.txt" containing "old"
    And the user will pick the outside folder "exports"
    And I choose a folder
    When I export "imported" from the "workspaces" root into the granted folder as "snapshot-1"
    Then the operation fails with an already exists error
    And the outside folder has a file "exports/snapshot-1/a.txt" containing "old"

  Scenario Outline: An export name that is not a plain name is refused without using up the grant
    Given the "workspaces" root holds a file "imported/a.txt" containing "a"
    And the outside folder holds a folder "exports"
    And the user will pick the outside folder "exports"
    And I choose a folder
    When I export "imported" from the "workspaces" root into the granted folder as "<name>"
    Then the operation fails with an invalid path error
    When I export "imported" from the "workspaces" root into the granted folder as "good"
    Then the operation succeeds
    And the outside folder has a file "exports/good/a.txt" containing "a"

    Examples:
      | name  |
      | ..    |
      | a/b   |
      |       |
      | .     |
