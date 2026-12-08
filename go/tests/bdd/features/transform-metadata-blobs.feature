# Connection metadata (snippets and the like) is kept encrypted with the app's
# RSA key, compressed, in internal_data/<name>.blob. The Electron app did this
# in its hidden window with the public key handed over by the web view; here
# the key never leaves Go, and a name can only be letters, digits, "_" and "-".
# The Electron app answered an empty text when anything failed; here a missing
# or damaged blob is an error.
#
# Isolation: each scenario has its own temporary folders and its own in-memory
# key store, removed or dropped by the After hook. Safe to run in parallel.
Feature: Encrypted metadata blobs
  As a workbench user
  I want my connection metadata stored encrypted
  So that it cannot be read from the data folder

  Background:
    Given an empty workbench folder
    And a files service over the standard roots
    And a transform service

  Scenario: Saved metadata is stored unreadable and loads back unchanged
    When I save the metadata "token=hunter2" under the name "metadata_abc-1"
    Then the operation succeeds
    And the blob file "metadata_abc-1" does not contain "hunter2"
    When I load the metadata named "metadata_abc-1"
    Then the loaded metadata is "token=hunter2"

  Scenario: Saving again replaces the metadata
    Given I save the metadata "first" under the name "m"
    When I save the metadata "second" under the name "m"
    And I load the metadata named "m"
    Then the loaded metadata is "second"
    And the internal data folder holds 1 file

  Scenario: A name nothing was saved under is not found
    When I load the metadata named "nothing"
    Then the operation fails with a transform not found error

  Scenario Outline: A name that could reach another file is refused and nothing is written
    When I save the metadata "x" under the name "<name>"
    Then the operation fails with a transform invalid input error
    And the internal data folder holds 0 files

    Examples:
      | name       |
      |            |
      | ../escape  |
      | a/b        |
      | a.b        |
      | a b        |
      | x.blob     |
      | CON        |
      | nul        |
      | Com1       |
      | LPT9       |

  Scenario: Loading a name that could reach another file is refused
    When I load the metadata named "../escape"
    Then the operation fails with a transform invalid input error

  Scenario Outline: A blob that is damaged is an error, not an empty text
    Given the internal data folder holds the blob "broken" containing "<content>"
    When I load the metadata named "broken"
    Then the operation fails with a transform crypto error

    Examples:
      | content          |
      |                  |
      | ***not base64*** |
      | aGVsbG8=         |

  Scenario: A blob that was made with another key is an error
    Given I save the metadata "mine" under the name "m"
    And the transform service gets new keys
    When I load the metadata named "m"
    Then the operation fails with a transform crypto error
