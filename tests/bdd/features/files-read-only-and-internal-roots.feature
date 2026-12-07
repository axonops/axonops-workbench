# Two roots are restricted. logs is read only: only the logging service writes
# there. internalData holds the encrypted metadata blobs: a flat folder where
# only names ending in ".blob" are visible or usable.
#
# Isolation: each scenario works below its own temporary folder (see
# files-roots.feature). Safe to run in parallel.
Feature: Restricted roots
  As a workbench user
  I want the log folder to be unchangeable and the blob folder to hold only blobs
  So that a compromised web view cannot tamper with logs or plant other files

  Background:
    Given an empty workbench folder
    And a files service over the standard roots

  Scenario: The logs root can be read
    Given the "logs" root holds a file "session.log" containing "line one"
    When I read "session.log" from the "logs" root
    Then the operation succeeds
    And the text read is "line one"

  Scenario: Every changing operation on the logs root is refused
    Given the "logs" root holds a file "session.log" containing "line one"
    When I attempt every changing operation on "session.log" in the "logs" root
    Then the operation fails with a read only root error
    And the "logs" root has a file "session.log" containing "line one"
    And the folder "." of the "logs" root holds exactly "session.log"

  Scenario: A refused import into the logs root does not use up the grant
    Given the outside folder holds a file "a.txt" containing "a"
    And the "workspaces" root holds a folder "d"
    And the user will pick the outside file "a.txt"
    When I choose to open a file
    And I import the granted file into "copy.txt" in the "logs" root
    Then the operation fails with a read only root error
    When I import the granted file into "d/copy.txt" in the "workspaces" root
    Then the operation succeeds
    And the "workspaces" root has a file "d/copy.txt" containing "a"

  Scenario: A blob can be written, read, listed and renamed
    When I write "encrypted" to "metadata_c1.blob" in the "internalData" root
    And I rename "metadata_c1.blob" to "metadata_c2.blob" in the "internalData" root
    And I read "metadata_c2.blob" from the "internalData" root
    Then the operation succeeds
    And the text read is "encrypted"
    And the folder "." of the "internalData" root holds exactly "metadata_c2.blob"

  Scenario Outline: Names that are not flat blobs are refused in the internalData root
    Given the "internalData" root holds a file "metadata_c1.blob" containing "enc"
    When I attempt every operation on "<name>" in the "internalData" root
    Then the operation fails with an invalid path error
    And the folder "." of the "internalData" root holds exactly "metadata_c1.blob"

    Examples:
      | name         |
      | x.txt        |
      | sub/x.blob   |
      | .blob        |
      | x.blob.txt   |
      | config.cfg   |

  Scenario: Other files in the internalData folder are invisible in a listing
    Given the "internalData" root holds a file "metadata_c1.blob" containing "enc"
    And the "internalData" root holds a file "other.txt" containing "x"
    When I list "." in the "internalData" root
    Then the listing is exactly "metadata_c1.blob"

  Scenario Outline: The internalData root cannot be given other names by moving or copying
    Given the "internalData" root holds a file "metadata_c1.blob" containing "enc"
    When I <operation> "metadata_c1.blob" to "x.txt" in the "internalData" root
    Then the operation fails with an invalid path error
    And the folder "." of the "internalData" root holds exactly "metadata_c1.blob"

    Examples:
      | operation |
      | rename    |
      | copy      |

  Scenario: The internalData root has no sub-folders
    When I make the folder "dir" in the "internalData" root
    Then the operation fails with an invalid path error
