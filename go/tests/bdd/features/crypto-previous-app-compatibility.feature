# Secrets saved by the previous (Electron) version of the workbench must stay
# readable. The samples come from testdata/interop.json, produced by the
# previous app's own encryption library with throwaway keys.
Feature: Reading data written by the previous app
  As a workbench user upgrading from the previous version
  I want my saved passwords and metadata to open unchanged
  So that I do not have to enter them again

  Scenario Outline: Text encrypted by the previous app is decrypted
    Given the previous app encrypted its "<sample>" sample with a <bits>-bit key using its <engine> engine
    When I decrypt the ciphertext
    Then the operation succeeds
    And the decrypted text is the sample's original text

    Examples:
      | bits | engine  | sample                       |
      | 1024 | browser | one-byte                     |
      | 1024 | node    | ascii-password               |
      | 2048 | browser | utf8                         |
      | 2048 | node    | utf8                         |
      | 2048 | browser | exactly-max                  |
      | 2048 | node    | max-plus-one                 |
      | 2048 | browser | about-1k                     |
      | 2048 | node    | utf8-across-chunk-boundary   |
      | 2048 | node    | empty                        |

  Scenario Outline: A metadata blob written by the previous app is opened
    Given the previous app sealed a metadata blob with a <bits>-bit key using its <engine> engine
    When I open the metadata blob
    Then the operation succeeds
    And the opened text is the sample's original text

    Examples:
      | bits | engine  |
      | 1024 | browser |
      | 1024 | node    |
      | 2048 | browser |
      | 2048 | node    |

  Scenario: A secret the previous app could not encrypt and stored as plain text is refused
    Given the previous app stored a secret as plain text because it could not encrypt it
    When I decrypt the ciphertext
    Then the operation fails with an invalid ciphertext error
    And no text is returned
