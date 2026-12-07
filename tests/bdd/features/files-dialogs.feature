# Files and folders outside the roots are reached only through a native
# dialog the user answers. The web view never learns the path: it gets a grant
# (an opaque token and the base name) for each pick.
#
# The native dialog is replaced by a scripted stand-in that "picks" files in a
# folder that belongs to no root. Isolation: each scenario works below its own
# temporary folder (see files-roots.feature); the stand-in is per scenario and
# any dialog left open is released by the After hook. The 256-grant scenarios
# create a few hundred tiny files. Safe to run in parallel.
Feature: Native dialogs and grants
  As a workbench user
  I want to choose files and folders in a native dialog
  So that the app can use exactly what I picked and nothing else

  Background:
    Given an empty workbench folder
    And a files service over the standard roots
    And the outside folder holds a file "key.pem" containing "PRIVATE"

  Scenario: Picking a file gives one grant that shows only the file name
    Given the user will pick the outside file "key.pem"
    When I choose to open a file
    Then I receive 1 grant
    And the grant is an openFile grant named "key.pem"
    And the grants reveal only a base name and an opaque token

  Scenario: Picking several files gives one distinct grant for each
    Given the outside folder holds a file "b.pem" containing "B"
    And the user will pick the outside files "key.pem" and "b.pem"
    When I choose to open several files
    Then I receive 2 grants
    And the grants have different tokens
    And the grants reveal only a base name and an opaque token

  Scenario: Choosing where to save gives a save grant for a file that does not exist yet
    Given the user will pick the outside file "export.json"
    When I choose where to save a file
    Then I receive 1 grant
    And the grant is a saveFile grant named "export.json"
    And the outside folder has no entry "export.json"

  Scenario: Picking a folder gives a folder grant named after the folder
    Given the outside folder holds a folder "WorkspaceToImport"
    And the user will pick the outside folder "WorkspaceToImport"
    When I choose a folder
    Then I receive 1 grant
    And the grant is a folder grant named "WorkspaceToImport"
    And the grants reveal only a base name and an opaque token

  Scenario: A folder grant shows a masked place, never the path
    Given the outside folder holds a folder "WorkspaceToImport"
    And the user will pick the outside folder "WorkspaceToImport"
    When I choose a folder
    Then the grant shows the display text "…/WorkspaceToImport"
    And the grants reveal only a base name and an opaque token

  Scenario: A file grant has no display text
    Given the user will pick the outside file "key.pem"
    When I choose to open a file
    Then the grant shows the display text ""

  Scenario: Cancelling the dialog gives no grants and no error
    Given the user will cancel the dialog
    When I choose to open a file
    Then the operation succeeds
    And I receive no grants

  Scenario: A dialog cannot be reopened straight after one was cancelled
    Given the user will cancel the dialog
    When I choose to open a file
    Then the operation succeeds
    When I choose to open a file
    Then the operation fails with a dialog already open error
    When 1 second passes
    And the user will pick the outside file "key.pem"
    And I choose to open a file
    Then I receive 1 grant

  Scenario: The title and filters the web view asks for reach the dialog
    Given the user will pick the outside file "key.pem"
    When I choose to open a file titled "Select the key" with the filter "Keys" for "pem" and "key"
    Then the operation succeeds
    And the dialog shown was an open dialog titled "Select the key" with the filter "Keys"

  Scenario Outline: Options the web view must not control are refused before any dialog is shown
    When I ask for a dialog with the invalid option "<option>"
    Then the operation fails with an invalid path error
    And no dialog was shown
    And I receive no grants

    Examples:
      | option                          |
      | a title of 129 bytes            |
      | a title with a line feed        |
      | a wildcard extension            |
      | an extension with a semicolon   |
      | a filter without extensions     |
      | a filter name with a semicolon  |
      | nine filters                    |
      | a default name in an open       |
      | a default name leaving a folder |
      | several files in a save         |

  Scenario Outline: A dialog answer that is not a usable path mints nothing
    Given the dialog answers with a "<answer>" path
    When I choose to open a file
    Then the operation fails with a dialog unavailable error
    And I receive no grants

    Examples:
      | answer   |
      | relative |
      | missing  |
      | folder   |
      | empty    |

  Scenario: A dialog that cannot be shown is reported as unavailable
    Given the dialog cannot be shown
    When I choose to open a file
    Then the operation fails with a dialog unavailable error
    And the error is a bare sentinel

  Scenario: Without native dialogs choosing fails as unavailable
    Given the files service has no native dialogs
    When I choose a folder
    Then the operation fails with a dialog unavailable error

  Scenario: A dialog that returns more files than allowed is refused
    Given a dialog may return at most 2 files
    And the user will pick 3 files from the outside folder
    When I choose to open several files
    Then the operation fails with a dialog unavailable error
    And I receive no grants

  Scenario: A single-choice dialog that returns two files is refused
    Given the user will pick the outside files "key.pem" and "key.pem"
    When I choose to open a file
    Then the operation fails with a dialog unavailable error
    And I receive no grants

  Scenario: A second dialog while one is open is refused and the first still completes
    Given the user will pick the outside file "key.pem"
    And a dialog is open and waiting for the user
    When I choose a folder
    Then the operation fails with a dialog already open error
    When the user answers the open dialog
    Then the operation succeeds
    And I receive 1 grant

  Scenario: A new dialog is accepted once the earlier one was answered
    Given the user will pick the outside file "key.pem"
    And a dialog is open and waiting for the user
    And the user answers the open dialog
    And the user will pick the outside file "key.pem"
    When I choose to open a file
    Then the operation succeeds
    And I receive 1 grant

  Scenario: Cancelling the request while a dialog is open returns at once with no grants
    Given the user will pick the outside file "key.pem"
    And a dialog is open and waiting for the user
    When the caller cancels the open dialog
    Then the operation fails with a cancelled error
    And I receive no grants

  Scenario: An answer that arrives after cancellation mints nothing
    # With room for a single grant, a grant minted from the late answer would
    # make the next pick fail with "too many entries".
    Given at most 1 grants may be outstanding
    And the user will pick the outside file "key.pem"
    And a dialog is open and waiting for the user
    And the caller cancels the open dialog
    And the user answers after the cancellation
    And the user will pick the outside file "key.pem"
    When I choose to open a file once the cancelled dialog has finished
    Then the operation succeeds
    And I receive 1 grant

  Scenario: A dialog is not shown for a request that is already cancelled
    Given the user will pick the outside file "key.pem"
    And the caller's request is cancelled
    When I choose to open a file
    Then the operation fails with a cancelled error
    And no dialog was shown

  Scenario: At most 256 grants may be outstanding
    Given the user will pick 64 files from the outside folder
    And the user will pick 64 files from the outside folder
    And the user will pick 64 files from the outside folder
    And the user will pick 64 files from the outside folder
    And the user will pick the outside file "key.pem"
    When I choose to open several files
    And I choose to open several files
    And I choose to open several files
    And I choose to open several files
    Then I receive 64 grants
    When I choose to open a file
    Then the operation fails with a too many entries error
    And I receive no grants

  Scenario: A dialog that fails part-way leaves no grants outstanding
    # Three full dialogs use 192 of the 256 grants. The failed dialog would
    # take the remaining room if its good picks were not withdrawn, so the
    # last full dialog could not be granted.
    Given the user will pick 64 files from the outside folder
    And the user will pick 64 files from the outside folder
    And the user will pick 64 files from the outside folder
    And the user will pick 64 files from the outside folder, the last one not a usable path
    And the user will pick 64 files from the outside folder
    When I choose to open several files
    And I choose to open several files
    And I choose to open several files
    And I choose to open several files
    Then the operation fails with a dialog unavailable error
    When I choose to open several files
    Then the operation succeeds
    And I receive 64 grants
