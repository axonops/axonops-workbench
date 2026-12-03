# The system keychain can be unavailable, locked or cancelled, and the web
# view is untrusted. These scenarios cover what the web view learns when
# something goes wrong, and what it can never reach.
#
# Isolation: every scenario gets its own in-memory keychain. The real
# operating system keychain is never used.
Feature: Keychain safety against a compromised renderer
  As a workbench user
  I want keychain failures to reveal nothing about my system or my secrets
  So that a bug or an injected script cannot learn more than it is allowed to

  Background:
    Given an in-memory keychain

  Scenario: The web view can only read, store and delete a slot
    Then the renderer is limited to reading, storing and deleting a slot

  Scenario Outline: A keychain that fails is reported as unavailable, without details
    Given the keychain fails with "<detail>"
    When I <action>
    Then the operation fails with a keychain unavailable error
    And the error is a bare sentinel
    And the error message does not contain "<leak>"
    And the error message does not contain "/"
    And the error message does not contain "top-secret-value"
    And the error message names no keychain service

    Examples:
      | action                                                     | detail                                                          | leak               |
      | read the "varsValues" slot                                 | dbus: connection refused at /run/user/1000/bus                  | connection refused |
      | store "top-secret-value" in the "varsValues" slot          | collection /org/freedesktop/secrets/collection/login is locked  | locked             |
      | delete the "clusterSecrets" slot for connection "conn-1"   | Credential Manager denied AxonOpsWorkbenchClustersSecrets/conn-1 | denied             |
      | read the "contentProtection" slot                          | User cancelled the keychain unlock prompt                       | unlock prompt      |
      | store "top-secret-value" in the "aiAssistant" slot         | /Users/testuser/Library/Keychains/login.keychain-db is not writable  | login.keychain     |

  Scenario Outline: An error the keychain Store already mapped is still bare
    Given the keychain fails with its own error
    When I <action>
    Then the operation fails with a keychain unavailable error
    And the error is a bare sentinel
    And the error message does not contain "dbus"
    And the error message names no keychain service

    Examples:
      | action                                                   |
      | read the "varsManifest" slot                             |
      | store "value" in the "varsManifest" slot                 |
      | delete the "clusterSecrets" slot for connection "conn-1" |

  Scenario Outline: A request cancelled before it starts does nothing
    Given the "clusterSecrets" slot for connection "conn-1" holds "previous" in the keychain
    And the keychain request is cancelled before it starts
    When I <action>
    Then the operation fails with a cancelled error
    And the keychain was not contacted
    And the "clusterSecrets" slot for connection "conn-1" holds "previous"

    Examples:
      | action                                                          |
      | read the "clusterSecrets" slot for connection "conn-1"          |
      | store "replacement" in the "clusterSecrets" slot for connection "conn-1" |
      | delete the "clusterSecrets" slot for connection "conn-1"        |

  Scenario Outline: The encryption key pair cannot be reached through a slot
    Given the workbench keeps its encryption keys in the keychain
    And I encrypt "first use" with keys kept in the keychain
    When I <action> the "<slot>" slot
    Then the operation fails with an invalid slot error
    And the keychain was not contacted
    And the keychain now holds an encryption key pair

    Examples:
      | action | slot                       |
      | read   | AxonOpsWorkbenchPrivateKey |
      | read   | AxonOpsWorkbenchPublicKey  |
      | read   | privateKey                 |
      | read   | publicKey                  |
      | read   | key                        |
      | delete | AxonOpsWorkbenchPrivateKey |
      | delete | AxonOpsWorkbenchPublicKey  |

  Scenario Outline: The encryption key pair cannot be overwritten through a slot
    Given the workbench keeps its encryption keys in the keychain
    And I encrypt "first use" with keys kept in the keychain
    When I store "attacker-key" in the "<slot>" slot
    Then the operation fails with an invalid slot error
    And the keychain was not contacted
    And that ciphertext still decrypts to "first use" with keys kept in the keychain

    Examples:
      | slot                       |
      | AxonOpsWorkbenchPrivateKey |
      | AxonOpsWorkbenchPublicKey  |

  Scenario: Another connection id cannot be used to read the key pair
    Given the workbench keeps its encryption keys in the keychain
    And I encrypt "first use" with keys kept in the keychain
    When I read the "clusterSecrets" slot for connection "key"
    Then the operation fails with a keychain not found error
