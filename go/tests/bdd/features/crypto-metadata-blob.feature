# Metadata files are stored as a compressed, encrypted envelope. These
# scenarios cover sealing and opening it, and the limits that stop a damaged
# or hostile file from exhausting memory.
Feature: Encrypted metadata blobs
  As a workbench user
  I want my connection metadata sealed in the same envelope as before
  So that files written by either app generation can be opened by the other

  Scenario Outline: A sealed blob opens to the original text
    Given a workbench with no encryption keys yet
    When I seal "<text>" as a metadata blob
    And I open the metadata blob
    Then the operation succeeds
    And the opened text equals the original

    Examples:
      | text                     |
      |                          |
      | {a:1}                    |
      | 日本語-€                  |

  Scenario: A large sealed blob opens to the original text
    Given a workbench with no encryption keys yet
    When I seal a text of 5000 bytes as a metadata blob
    And I open the metadata blob
    Then the opened text equals the original

  Scenario Outline: Values that are not a metadata blob are rejected
    Given a workbench that already has encryption keys
    When I open "<value>"
    Then the operation fails with an invalid ciphertext error
    And no text is returned

    Examples:
      | value |
      |       |
      | %%%   |
      | AAAA  |

  Scenario: Data that is not compressed is rejected
    Given a workbench that already has encryption keys
    And the blob is replaced by data that is not compressed
    When I open the metadata blob
    Then the operation fails with an invalid ciphertext error

  Scenario: A blob that was cut in half is rejected
    Given a workbench that already has encryption keys
    And a text "metadata" sealed as a blob by this workbench
    And the blob is cut in half
    When I open the metadata blob
    Then the operation fails with an invalid ciphertext error
    And no text is returned

  Scenario: A blob that was compressed but never encrypted is rejected
    Given a workbench that already has encryption keys
    And the blob is replaced by data that was compressed but never encrypted
    When I open the metadata blob
    Then the operation fails with an invalid ciphertext error
    And no text is returned

  Scenario: A blob sealed by another workbench is rejected
    Given a workbench that already has encryption keys
    And another workbench with its own encryption keys
    And another workbench sealed "foreign" as a blob
    When I open the metadata blob
    Then the operation fails with an invalid ciphertext error

  Scenario: A blob that expands beyond the limit when decompressed is rejected
    Given a workbench that already has encryption keys
    And the blob is replaced by compressed data that expands to 8 MiB
    When I open the metadata blob
    Then the operation fails with an invalid ciphertext error
    And no text is returned

  Scenario: A blob over the maximum size is rejected before it is read
    Given a workbench that already has encryption keys
    When I open a blob one character over the maximum size
    Then the operation fails with an input too large error
    And no text is returned
