# The encryption keys live in the same keychain as the slots, under the entry
# names the previous app used. These scenarios check that the encryption
# service works on top of the keychain and keeps those names.
#
# Isolation: every scenario gets its own in-memory keychain. The real
# operating system keychain is never used.
Feature: Encryption keys kept in the keychain
  As a workbench user
  I want the encryption keys stored where the previous app stored them
  So that the passwords I already saved stay readable after upgrading

  Background:
    Given an in-memory keychain

  Scenario: The key pair is created under the previous app's entry names
    Given the workbench keeps its encryption keys in the keychain
    When I encrypt "first use" with keys kept in the keychain
    Then the operation succeeds
    And the keychain was asked to store exactly these entries:
      | service                    | account |
      | AxonOpsWorkbenchPublicKey  | key     |
      | AxonOpsWorkbenchPrivateKey | key     |

  Scenario: Text encrypted with keychain keys decrypts after a restart
    Given the workbench keeps its encryption keys in the keychain
    And I encrypt "survives a restart" with keys kept in the keychain
    And the workbench is restarted over the same keychain
    When I decrypt that ciphertext with keys kept in the keychain
    Then the decrypted text from the keychain keys is "survives a restart"
    And the keychain was asked to store exactly these entries:
      | service                    | account |
      | AxonOpsWorkbenchPublicKey  | key     |
      | AxonOpsWorkbenchPrivateKey | key     |

  Scenario: A keychain that is down is reported as a key store failure
    Given the workbench keeps its encryption keys in the keychain
    And the keychain fails with "dbus: connection refused at /run/user/1000/bus"
    When I encrypt "never stored" with keys kept in the keychain
    Then the operation fails with a key store error
    And the error message does not contain "/run/user"
    And the error message does not contain "never stored"
