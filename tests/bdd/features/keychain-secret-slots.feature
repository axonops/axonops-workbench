# The web view keeps a few secrets in the operating system keychain through
# five fixed slots. These scenarios cover what it may store and read in them,
# and which requests are refused before the keychain is touched.
#
# Isolation: every scenario gets its own in-memory keychain. The real
# operating system keychain is never used.
Feature: Keychain secret slots
  As a workbench user
  I want my connection secrets and privacy settings kept in the system keychain
  So that they are never written to the workbench files

  Background:
    Given an in-memory keychain

  Scenario Outline: A value stored in a fixed slot can be read back
    When I store "<value>" in the "<slot>" slot
    And I read the "<slot>" slot
    Then the value read is "<value>"

    Examples:
      | slot              | value                 |
      | varsManifest      | manifest-v1           |
      | varsValues        | values-v1             |
      | contentProtection | true                  |
      | aiAssistant       | false                 |
      | varsValues        | pässwörd-日本-🔑      |

  Scenario: Storing again replaces the previous value
    Given the "contentProtection" slot holds "true" in the keychain
    When I store "false" in the "contentProtection" slot
    Then the operation succeeds
    And the "contentProtection" slot holds "false"

  Scenario: An empty value can be stored and read back
    When I store "" in the "varsManifest" slot
    And I read the "varsManifest" slot
    Then the value read is ""

  Scenario Outline: A slot that was never written is reported as not found
    When I read the "<slot>" slot
    Then the operation fails with a keychain not found error

    Examples:
      | slot              |
      | varsManifest      |
      | varsValues        |
      | contentProtection |
      | aiAssistant       |

  Scenario: Fixed slots do not affect each other
    Given the "varsManifest" slot holds "manifest" in the keychain
    And the "varsValues" slot holds "values" in the keychain
    When I store "true" in the "aiAssistant" slot
    Then the "varsManifest" slot holds "manifest"
    And the "varsValues" slot holds "values"
    And the "contentProtection" slot holds nothing

  Scenario: Secrets are kept separately for each connection
    When I store "secrets-of-one" in the "clusterSecrets" slot for connection "6f1c2e4a-9b7d-4c1e-8a55-0d2b3c4d5e6f"
    And I store "secrets-of-two" in the "clusterSecrets" slot for connection "0a9b8c7d-6e5f-4a3b-9c2d-1e0f9a8b7c6d"
    Then the "clusterSecrets" slot for connection "6f1c2e4a-9b7d-4c1e-8a55-0d2b3c4d5e6f" holds "secrets-of-one"
    And the "clusterSecrets" slot for connection "0a9b8c7d-6e5f-4a3b-9c2d-1e0f9a8b7c6d" holds "secrets-of-two"
    And the "clusterSecrets" slot for connection "another-connection" holds nothing

  Scenario: Connection secrets can be removed
    Given the "clusterSecrets" slot for connection "conn-1" holds "secret" in the keychain
    And the "clusterSecrets" slot for connection "conn-2" holds "other" in the keychain
    When I delete the "clusterSecrets" slot for connection "conn-1"
    Then the operation succeeds
    And the "clusterSecrets" slot for connection "conn-1" holds nothing
    And the "clusterSecrets" slot for connection "conn-2" holds "other"

  Scenario: Removing secrets that do not exist is not an error
    When I delete the "clusterSecrets" slot for connection "never-saved"
    Then the operation succeeds

  Scenario: Removing the same secrets twice is not an error
    Given the "clusterSecrets" slot for connection "conn-1" holds "secret" in the keychain
    When I delete the "clusterSecrets" slot for connection "conn-1"
    And I delete the "clusterSecrets" slot for connection "conn-1"
    Then the operation succeeds
    And the "clusterSecrets" slot for connection "conn-1" holds nothing

  Scenario Outline: Only connection secrets can be deleted
    Given the "<slot>" slot holds "keep-me" in the keychain
    When I delete the "<slot>" slot
    Then the operation fails with an invalid slot error
    And the keychain was not contacted
    And the "<slot>" slot holds "keep-me"

    Examples:
      | slot              |
      | varsManifest      |
      | varsValues        |
      | contentProtection |
      | aiAssistant       |

  Scenario Outline: Unknown slots are refused without touching the keychain
    When I <action> the "<slot>" slot
    Then the operation fails with an invalid slot error
    And the keychain was not contacted

    Examples:
      | action | slot           |
      | read   | unknown        |
      | read   |                |
      | read   | ClusterSecrets |
      | delete | unknown        |
      | delete |                |

  Scenario: Storing into an unknown slot is refused without touching the keychain
    When I store "value" in the "unknown" slot
    Then the operation fails with an invalid slot error
    And the keychain was not contacted

  Scenario: Reading a fixed slot refuses a connection id
    When I read the "varsManifest" slot for connection "conn-1"
    Then the operation fails with an invalid slot error
    And the keychain was not contacted

  Scenario: Storing into a fixed slot refuses a connection id
    When I store "value" in the "varsValues" slot for connection "conn-1"
    Then the operation fails with an invalid slot error
    And the keychain was not contacted

  Scenario Outline: Connection secrets refuse an invalid connection id
    When I read the "clusterSecrets" slot for a connection id <kind>
    Then the operation fails with an invalid connection id error
    And the keychain was not contacted

    Examples:
      | kind                           |
      | that is empty                  |
      | of 129 characters              |
      | containing a slash             |
      | containing a colon             |
      | containing a line break        |
      | containing a tab               |
      | containing a NUL byte          |
      | containing a delete character  |
      | that is not valid UTF-8        |

  Scenario Outline: Storing and deleting also refuse an invalid connection id
    When I store "secret" in the "clusterSecrets" slot for a connection id <kind>
    And I delete the "clusterSecrets" slot for a connection id <kind>
    Then the operation fails with an invalid connection id error
    And the keychain was not contacted

    Examples:
      | kind                    |
      | that is empty           |
      | containing a slash      |
      | containing a colon      |
      | that is not valid UTF-8 |

  Scenario Outline: Connection ids at the limit or in other alphabets are accepted
    When I store "secret" in the "clusterSecrets" slot for a connection id <kind>
    And I read the "clusterSecrets" slot for a connection id <kind>
    Then the value read is "secret"

    Examples:
      | kind                      |
      | of exactly 128 characters |
      | made of non-Latin letters |

  Scenario: A value of exactly 64 KiB is accepted
    When I store a value of 65536 bytes in the "varsValues" slot
    And I read the "varsValues" slot
    Then the value read is 65536 bytes long

  Scenario: A value one byte over 64 KiB is refused and nothing is stored
    Given the "varsValues" slot holds "previous" in the keychain
    When I store a value of 65537 bytes in the "varsValues" slot
    Then the operation fails with a keychain value too large error
    And the keychain was not contacted
    And the "varsValues" slot holds "previous"

  Scenario Outline: A value the facade cannot keep faithfully is refused
    Given the "varsValues" slot holds "previous" in the keychain
    When I store a value <kind> in the "varsValues" slot
    Then the operation fails with a rejected keychain value error
    And the keychain was not contacted
    And the "varsValues" slot holds "previous"

    Examples:
      | kind                    |
      | containing a NUL byte   |
      | that is not valid UTF-8 |

  Scenario: Values up to the Windows limit are accepted
    Given the platform keychain holds at most 2560 bytes per value
    When I store a value of 2560 bytes in the "varsValues" slot
    And I read the "varsValues" slot
    Then the value read is 2560 bytes long

  Scenario Outline: Values over the Windows limit are refused, never truncated
    Given the platform keychain holds at most 2560 bytes per value
    And the "<slot>" slot holds "previous" in the keychain
    When I store a value of <size> bytes in the "<slot>" slot
    Then the operation fails with a keychain value too large error
    And the "<slot>" slot holds "previous"

    Examples:
      | slot         | size  |
      | varsValues   | 2561  |
      | varsManifest | 3000  |
      | varsValues   | 65536 |

  Scenario: A value over the Windows limit is not stored for a connection either
    Given the platform keychain holds at most 2560 bytes per value
    When I store a value of 2561 bytes in the "clusterSecrets" slot for connection "conn-1"
    Then the operation fails with a keychain value too large error
    And the "clusterSecrets" slot for connection "conn-1" holds nothing
