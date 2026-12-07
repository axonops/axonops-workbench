# Encrypting and decrypting the short secrets the workbench stores, such as
# connection passwords. Decryption is strict: anything that is not a genuine
# ciphertext for this workbench's key is refused, and never handed back as if
# it were the secret.
Feature: Text encryption
  As a workbench user
  I want my saved passwords encrypted with my own key
  So that they cannot be read from the files they are stored in

  Scenario Outline: Text survives an encrypt and decrypt round trip
    Given a workbench with no encryption keys yet
    When I encrypt "<text>"
    And I decrypt the ciphertext
    Then the operation succeeds
    And the decrypted text equals the original
    And the ciphertext differs from the text

    Examples:
      | text                         |
      |                              |
      | a                            |
      | p@ssw0rd!-Cassandra#1        |
      | pässwörd-€-日本語-🔑           |

  Scenario Outline: Text longer than one block is split and restored
    Given a workbench with no encryption keys yet
    When I encrypt a text of <size> bytes
    And I decrypt the ciphertext
    Then the decrypted text equals the original

    Examples:
      | size  |
      | 86    |
      | 87    |
      | 1000  |
      | 20000 |

  Scenario: Multi-byte characters that straddle a block boundary are restored
    Given a workbench with no encryption keys yet
    When I encrypt "€€€€€€€€€€€€€€€€€€€€€€€€€€€€€€€€€€€€€€€€€€€€€€€€€€€€€"
    And I decrypt the ciphertext
    Then the decrypted text equals the original

  Scenario: Encrypting the same text twice gives different ciphertexts that both decrypt
    Given a workbench with no encryption keys yet
    When I encrypt "same-text"
    And I encrypt "same-text" again
    Then the two ciphertexts differ
    And both ciphertexts decrypt to "same-text"

  Scenario: Decrypting an empty value returns an empty text
    Given a workbench with no encryption keys yet
    When I decrypt ""
    Then the operation succeeds
    And the decrypted text is ""

  Scenario: A text at the maximum size is accepted
    Given a workbench with no encryption keys yet
    When I encrypt a text of exactly the maximum size
    Then the operation succeeds

  Scenario: A text over the maximum size is rejected
    Given a workbench with no encryption keys yet
    When I encrypt a text one byte over the maximum size
    Then the operation fails with an input too large error
    And no text is returned

  Scenario: A ciphertext over the maximum size is rejected
    Given a workbench that already has encryption keys
    When I decrypt a ciphertext one character over the maximum size
    Then the operation fails with an input too large error
    And no text is returned

  Scenario: A ciphertext made with another key cannot be decrypted
    Given a workbench that already has encryption keys
    And another workbench with its own encryption keys
    And another workbench encrypted "someone-elses-secret"
    When I decrypt the ciphertext
    Then the operation fails with an invalid ciphertext error
    And no text is returned

  Scenario: Replacing the workbench keys makes older ciphertexts unreadable
    Given a workbench that already has encryption keys
    And a text "old-secret" encrypted by this workbench
    And the workbench's encryption keys are replaced with new ones
    When I decrypt the ciphertext
    Then the operation fails with an invalid ciphertext error

  Scenario Outline: A ciphertext that was cut short is rejected
    Given a workbench that already has encryption keys
    And a text "will-be-truncated" encrypted by this workbench
    And the ciphertext is cut short by <bytes> bytes
    When I decrypt the ciphertext
    Then the operation fails with an invalid ciphertext error
    And no text is returned

    Examples:
      | bytes |
      | 1     |
      | 64    |
      | 127   |

  Scenario: A ciphertext with a changed byte is rejected
    Given a workbench that already has encryption keys
    And a text "will-be-tampered" encrypted by this workbench
    And one byte of the ciphertext is altered
    When I decrypt the ciphertext
    Then the operation fails with an invalid ciphertext error
    And no text is returned

  Scenario Outline: Values that are not ciphertext are rejected
    Given a workbench that already has encryption keys
    When I decrypt "<value>"
    Then the operation fails with an invalid ciphertext error
    And no text is returned

    Examples:
      | value        |
      | not base64!  |
      | %%%          |
      | ====         |
      | AAAA         |

  Scenario: Decrypting before any key exists fails and creates nothing
    Given a workbench with no encryption keys yet
    When I decrypt "AAAA"
    Then the operation fails with a key not found error
    And the key store holds no keys

  Scenario: A value that an older version stored as plain text is not mistaken for a secret
    Given a workbench that already has encryption keys
    When I decrypt "plain-secret"
    Then the operation fails with an invalid ciphertext error
    And no text is returned
