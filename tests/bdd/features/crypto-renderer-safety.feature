# The web view is untrusted. It may ask for text to be encrypted or decrypted
# and nothing else, and what it gets back, including errors, must never
# expose keys, the secrets being processed or details of the key store.
Feature: Encryption safety against a compromised renderer
  As a workbench user
  I want the web view to be unable to extract my keys
  So that a bug or an injected script cannot steal them

  Scenario: The web view can only encrypt and decrypt
    Given a workbench with no encryption keys yet
    Then the renderer is limited to encrypting and decrypting text

  Scenario: Key store failure details do not reach the web view or the log
    Given a workbench that already has encryption keys
    And the key store is unavailable
    When I encrypt "top-secret-password"
    Then the operation fails with a key store error
    And the error message does not contain "keychain exploded"
    And the error message does not contain "/home/user"
    And the error message reveals no key material, text or ciphertext
    And the encryption log has entries
    And the encryption log does not contain "keychain exploded"
    And the encryption log does not contain "/home/user"
    And the encryption log reveals no key material, text or ciphertext

  Scenario: A rejected ciphertext is not echoed back in the error or the log
    Given a workbench that already has encryption keys
    And a text "echo-me-not" encrypted by this workbench
    And one byte of the ciphertext is altered
    When I decrypt the ciphertext
    Then the operation fails with an invalid ciphertext error
    And the error message reveals no key material, text or ciphertext
    And the encryption log has entries
    And the encryption log reveals no key material, text or ciphertext

  Scenario: An unreadable private key is not echoed in the error or the log
    Given a workbench whose stored private key cannot be read as a key
    When I encrypt "never-in-the-log"
    Then the operation fails with an invalid key error
    And the error message reveals no key material, text or ciphertext
    And the encryption log reveals no key material, text or ciphertext

  Scenario: Successful operations leave no secrets in the log
    Given a workbench with no encryption keys yet
    When I encrypt "my-database-password"
    And I decrypt the ciphertext
    Then the operation succeeds
    And the encryption log has entries
    And the encryption log reveals no key material, text or ciphertext
