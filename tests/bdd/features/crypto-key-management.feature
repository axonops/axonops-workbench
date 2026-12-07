# The workbench keeps one RSA key pair, created the first time it is needed
# and shared with the previous app. These scenarios cover creating it, finding
# it again, and what happens when the key store misbehaves.
#
# The pair is checked the first time a workbench instance needs it, so
# scenarios that damage the store after the keys were created restart the
# workbench before asking again.
#
# Isolation: every scenario gets its own in-memory key store and log; nothing
# is shared and nothing is written to disk. Keys are 1024 bits to keep the run
# fast; the size does not change the behaviour described here.
Feature: Encryption key management
  As a workbench user
  I want the encryption keys to be created once and never lost or replaced by accident
  So that the passwords I have already saved stay readable

  Scenario: The first request creates the key pair and returns the public key
    Given a workbench with no encryption keys yet
    When I ask for the public key
    Then the operation succeeds
    And the public key is a valid RSA public key
    And the key store now holds a key pair

  Scenario: Asking again returns the same public key
    Given a workbench with no encryption keys yet
    When I ask for the public key
    And I ask for the public key again
    Then both answers are the same public key

  Scenario: A freshly created key pair can encrypt and decrypt
    Given a workbench with no encryption keys yet
    When I encrypt "first-use-password"
    And I decrypt the ciphertext
    Then the decrypted text is "first-use-password"

  Scenario: Only the private key is present, so the public key is derived from it
    Given a workbench that already has encryption keys
    And the public key is missing from the key store
    When I ask for the public key
    Then the operation succeeds
    And the public key is the one the workbench had before

  Scenario: Existing secrets stay readable after the public key was derived again
    Given a workbench that already has encryption keys
    And the public key is missing from the key store
    When I encrypt "kept-secret"
    And I decrypt the ciphertext
    Then the decrypted text is "kept-secret"

  Scenario: A private key that cannot be read is never overwritten
    Given a workbench whose stored private key cannot be read as a key
    When I ask for the public key
    Then the operation fails with an invalid key error
    And the stored private key is unchanged
    And the key store holds no public key

  Scenario: Encrypting with an unreadable private key present does not replace it
    Given a workbench whose stored private key cannot be read as a key
    When I encrypt "do-not-lose-me"
    Then the operation fails with an invalid key error
    And the stored private key is unchanged

  Scenario: A public key whose private key is gone is not used
    Given a workbench that already has encryption keys
    And the private key is missing from the key store
    And the workbench is restarted
    When I encrypt "would-be-lost"
    Then the operation fails with a key not found error
    And no text is returned
    And the key store holds no private key
    And the stored public key is unchanged

  Scenario: Asking for the public key when its private key is gone fails
    Given a workbench that already has encryption keys
    And the private key is missing from the key store
    And the workbench is restarted
    When I ask for the public key
    Then the operation fails with a key not found error
    And the key store holds no private key

  Scenario: A private key that belongs to a different pair is not used
    Given a workbench that already has encryption keys
    And the stored private key belongs to a different key pair
    And the workbench is restarted
    When I encrypt "would-be-lost"
    Then the operation fails with an invalid key error
    And the error message reveals no key material, text or ciphertext
    And the stored private key is unchanged
    And the stored public key is unchanged

  Scenario: A damaged public key is repaired from the private key
    Given a workbench that already has encryption keys
    And the stored public key is damaged
    When I ask for the public key
    Then the operation succeeds
    And the public key is the one the workbench had before
    And the stored public key is the one the workbench had before

  Scenario: Secrets stay readable after a damaged public key was repaired
    Given a workbench that already has encryption keys
    And the stored public key is damaged
    When I encrypt "repaired-secret"
    And I decrypt the ciphertext
    Then the decrypted text is "repaired-secret"

  Scenario: The private key is checked once, not on every encryption
    Given a workbench that already has encryption keys
    And the workbench is restarted
    When I encrypt "same-text" 3 times
    Then the operation succeeds
    And the private key was read from the key store 1 time

  Scenario: An unavailable key store is reported as such when asking for the public key
    Given a workbench with no encryption keys yet
    And the key store is unavailable
    When I ask for the public key
    Then the operation fails with a key store error

  Scenario: An unavailable key store is reported as such when decrypting
    Given a workbench that already has encryption keys
    And the key store is unavailable
    When I decrypt "AAAA"
    Then the operation fails with a key store error

  Scenario: A key store that refuses writes leaves no half-created key pair
    Given a workbench with no encryption keys yet
    And the key store refuses to save anything
    When I ask for the public key
    Then the operation fails with a key store error
    And the key store holds no keys

  Scenario: A request that was cancelled does nothing
    Given a workbench with no encryption keys yet
    And the request is cancelled before it starts
    When I encrypt "never-sent"
    Then the operation fails with a cancelled error
    And the key store holds no keys
