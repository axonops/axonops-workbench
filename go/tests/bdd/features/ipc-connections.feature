# The connections of a workspace (a list in the workspace's folder and one
# folder per connection) are kept by the main process behind the
# connections:* channels, over the sandboxed files service. The renderer names
# a workspace by its ID and a connection by its folder name, and never sends a
# path. Credentials are encrypted with the app's key and kept as ciphertexts;
# no file holds one in clear, and no answer carries one.
#
# Isolation: each scenario works in its own temporary workbench folder, removed
# in the After hook. Scenarios are parallel-safe.
Feature: Connections behind the IPC layer
  As a workbench user
  I want to add, edit and delete a connection and find it again after a restart
  So that my clusters are kept, and my passwords are not readable on disk

  Background:
    Given an empty workbench folder
    And the ipc layer over the real files, crypto and keychain services
    And a workspace "Main" exists with the ID "workspace-abc1234567"

  Scenario: A new workspace has no connections
    When the main window invokes "connections:list" with the payload {"workspaceId":"workspace-abc1234567"}
    Then 0 connections are listed

  Scenario: An added connection is listed with its password only as a ciphertext
    When the main window invokes "connections:save" with the payload {"workspaceId":"workspace-abc1234567","connection":{"name":"Production","cqlshrc":"[connection]\nhostname = 10.0.0.5\nport = 9042\n","info":{"id":"connection-aaaa111111","datacenter":"dc1","secrets":{"username":"cass-admin-7","password":"Zq9!hunter-two"}}}}
    Then the call succeeds
    When the main window invokes "connections:list" with the payload {"workspaceId":"workspace-abc1234567"}
    Then 1 connection is listed
    And the listed connection "Production" has its "password" secret as a ciphertext
    And the "password" secret of the listed connection "Production" opens to "Zq9!hunter-two"
    And the "username" secret of the listed connection "Production" opens to "cass-admin-7"
    And the answer does not contain "Zq9!hunter-two"
    And no file in the workbench folder contains "Zq9!hunter-two"
    And no file in the workbench folder contains "cass-admin-7"
    And the keychain entry of the connection "connection-aaaa111111" holds only ciphertexts
    And the manifest and the folder "Main" are private to the user

  Scenario: An added connection is still there after a restart
    Given the main window invokes "connections:save" with the payload {"workspaceId":"workspace-abc1234567","connection":{"name":"Production","cqlshrc":"[connection]\nhostname = 10.0.0.5\n","info":{"id":"connection-aaaa111111","datacenter":"dc1","secrets":{"password":"Zq9!hunter-two"}}}}
    When the app is restarted keeping its keys
    And the main window invokes "connections:list" with the payload {"workspaceId":"workspace-abc1234567"}
    Then 1 connection is listed
    And the "password" secret of the listed connection "Production" opens to "Zq9!hunter-two"
    And the file "Main/Production/config/cqlsh.rc" in the workspaces root contains "hostname = 10.0.0.5"
    And no file in the workbench folder contains "Zq9!hunter-two"

  Scenario: After a restart with a new key pair the stored ciphertexts are left as they are
    Given the main window invokes "connections:save" with the payload {"workspaceId":"workspace-abc1234567","connection":{"name":"Production","cqlshrc":"[connection]\nhostname = 10.0.0.5\n","info":{"id":"connection-aaaa111111","datacenter":"dc1","secrets":{"password":"Zq9!hunter-two"}}}}
    And the main window invokes "connections:list" with the payload {"workspaceId":"workspace-abc1234567"}
    And the connection files are noted
    When the app is restarted with a new key pair
    And the main window invokes "connections:list" with the payload {"workspaceId":"workspace-abc1234567"}
    Then 1 connection is listed
    And the listed connection "Production" has its "password" secret as a ciphertext
    And the connection files are as they were noted

  Scenario: The SSH tunnel's credentials are encrypted and its key never reaches a file
    When the main window invokes "connections:save" with the payload {"workspaceId":"workspace-abc1234567","connection":{"name":"Tunnelled","cqlshrc":"[connection]\nhostname = 127.0.0.1\n","info":{"id":"connection-bbbb222222","datacenter":"dc1","secrets":{"sshUsername":"tunnel-user","sshPassword":"tunnel-pass-4471","sshPassphrase":"key-phrase-8820"}},"ssh":{"host":"bastion.example","port":2222,"dstAddr":"10.0.0.5","dstPort":"9042","privatekey":"-----BEGIN KEY----- PRIVATE-KEY-MATERIAL-77"}}}
    Then the call succeeds
    When the main window invokes "connections:list" with the payload {"workspaceId":"workspace-abc1234567"}
    Then the listed connection "Tunnelled" has its "sshPassword" secret as a ciphertext
    And the listed connection "Tunnelled" has its "sshPrivatekey" secret as a ciphertext
    And the "sshPrivatekey" secret of the listed connection "Tunnelled" opens to "-----BEGIN KEY----- PRIVATE-KEY-MATERIAL-77"
    And the file "Main/Tunnelled/config/ssh-tunnel.json" in the workspaces root contains "bastion.example"
    And no file in the workbench folder contains "PRIVATE-KEY-MATERIAL-77"
    And no file in the workbench folder contains "tunnel-pass-4471"
    And no file in the workbench folder contains "key-phrase-8820"

  Scenario: An edited connection keeps its place, its folder follows its name and a new password replaces the old
    Given the main window invokes "connections:save" with the payload {"workspaceId":"workspace-abc1234567","connection":{"name":"Production","cqlshrc":"[connection]\nhostname = 10.0.0.5\n","info":{"id":"connection-aaaa111111","datacenter":"dc1","secrets":{"username":"cass-admin-7","password":"Zq9!hunter-two"}}}}
    When the main window invokes "connections:update" with the payload {"workspaceId":"workspace-abc1234567","folder":"Production","connection":{"name":"Live","cqlshrc":"[connection]\nhostname = 10.0.0.6\n","info":{"id":"connection-aaaa111111","datacenter":"dc2","secrets":{"password":"second-pass-55"}}}}
    Then the call succeeds
    When the app is restarted keeping its keys
    And the main window invokes "connections:list" with the payload {"workspaceId":"workspace-abc1234567"}
    Then 1 connection is listed
    And the "password" secret of the listed connection "Live" opens to "second-pass-55"
    And the "username" secret of the listed connection "Live" opens to "cass-admin-7"
    And the workspace folder "Main/Production" does not exist
    And the workspace folder "Main/Live" exists
    And no file in the workbench folder contains "second-pass-55"
    And no file in the workbench folder contains "Zq9!hunter-two"

  Scenario: Choosing to be asked for the credentials next time drops the stored ones
    Given the main window invokes "connections:save" with the payload {"workspaceId":"workspace-abc1234567","connection":{"name":"Production","cqlshrc":"[connection]\nhostname = 10.0.0.5\n","info":{"id":"connection-aaaa111111","datacenter":"dc1","secrets":{"password":"Zq9!hunter-two"}}}}
    When the main window invokes "connections:update" with the payload {"workspaceId":"workspace-abc1234567","folder":"Production","connection":{"name":"Production","cqlshrc":"[connection]\nhostname = 10.0.0.5\n","info":{"id":"connection-aaaa111111","datacenter":"dc1","credentials":{"auth":true}}}}
    Then the call succeeds
    And the keychain holds nothing for the connection "connection-aaaa111111"
    When the main window invokes "connections:list" with the payload {"workspaceId":"workspace-abc1234567"}
    Then the listed connection "Production" has no secrets

  Scenario: A deleted connection is gone after a restart and takes its folder and its credentials
    Given the main window invokes "connections:save" with the payload {"workspaceId":"workspace-abc1234567","connection":{"name":"Production","cqlshrc":"[connection]\nhostname = 10.0.0.5\n","info":{"id":"connection-aaaa111111","datacenter":"dc1","secrets":{"password":"Zq9!hunter-two"}}}}
    When the main window invokes "connections:delete" with the payload {"workspaceId":"workspace-abc1234567","folder":"Production"}
    Then the returned value is true
    When the app is restarted keeping its keys
    And the main window invokes "connections:list" with the payload {"workspaceId":"workspace-abc1234567"}
    Then 0 connections are listed
    And the workspace folder "Main/Production" does not exist
    And the keychain holds nothing for the connection "connection-aaaa111111"

  Scenario: A second connection with the same name is refused
    Given the main window invokes "connections:save" with the payload {"workspaceId":"workspace-abc1234567","connection":{"name":"Production","cqlshrc":"","info":{"id":"connection-aaaa111111","datacenter":"dc1"}}}
    When the main window invokes "connections:save" with the payload {"workspaceId":"workspace-abc1234567","connection":{"name":" production ","cqlshrc":"","info":{"id":"connection-cccc333333","datacenter":"dc1"}}}
    Then the call is refused
    And the workspace folder "Main/production" does not exist

  Scenario Outline: Input that is not a connection is refused and writes nothing
    When the main window invokes "connections:save" with the payload <payload>
    Then the call is refused
    And the refusal does not contain "Zq9!hunter-two"
    And no file in the workbench folder contains "Zq9!hunter-two"
    And nothing is written outside the workspaces root
    When the main window invokes "connections:list" with the payload {"workspaceId":"workspace-abc1234567"}
    Then 0 connections are listed

    Examples:
      | payload                                                                                                                                                                  |
      | {"workspaceId":"workspace-abc1234567","connection":{"name":"","cqlshrc":"","info":{"id":"connection-dddd444444","datacenter":"dc1"}}}                                    |
      | {"workspaceId":"workspace-abc1234567","connection":{"name":"a<b","cqlshrc":"","info":{"id":"connection-dddd444444","datacenter":"dc1"}}}                                |
      | {"workspaceId":"workspace-abc1234567","connection":{"name":"connections.json","cqlshrc":"","info":{"id":"connection-dddd444444","datacenter":"dc1"}}}                    |
      | {"workspaceId":"workspace-abc1234567","connection":{"name":"x","cqlshrc":"","info":{"id":"../escape","datacenter":"dc1"}}}                                              |
      | {"workspaceId":"workspace-abc1234567","connection":{"name":"x","cqlshrc":"","info":{"id":"connection-dddd444444","datacenter":"d<c"}}}                                   |
      | {"workspaceId":"workspace-abc1234567","connection":{"name":"x","cqlshrc":"[authentication]\\npassword = Zq9!hunter-two\\n","info":{"id":"connection-dddd444444","datacenter":"dc1"}}} |
      | {"workspaceId":"workspace-abc1234567","connection":{"name":"x","cqlshrc":"","info":{"id":"connection-dddd444444","datacenter":"dc1","secrets":{"admin":"Zq9!hunter-two"}}}} |
      | {"workspaceId":"workspace-abc1234567","connection":{"name":"x","cqlshrc":"","info":{"id":"connection-dddd444444","datacenter":"dc1","secrets":{"password":""}}}}          |
      | {"workspaceId":"workspace-abc1234567","connection":{"name":"x","cqlshrc":"","info":{"id":"connection-dddd444444","datacenter":"dc1","secrets":{"password":"Zq9!hunter-two"}},"ssh":{"host":"h","port":"99999","dstAddr":"d","dstPort":"1"}}} |
      | {"workspaceId":"workspace-abc1234567","connection":{"name":"x","path":"/etc","cqlshrc":"","info":{"id":"connection-dddd444444","datacenter":"dc1"}}}                    |
      | {"workspaceId":"workspace-nothere00","connection":{"name":"x","cqlshrc":"","info":{"id":"connection-dddd444444","datacenter":"dc1"}}}                                    |
      | {"workspaceId":"../escape","connection":{"name":"x","cqlshrc":"","info":{"id":"connection-dddd444444","datacenter":"dc1"}}}                                              |

  Scenario Outline: A folder that is not a plain connection folder name is refused
    When the main window invokes "<channel>" with the payload {"workspaceId":"workspace-abc1234567","folder":"<folder>"}
    Then the call is refused

    Examples:
      | channel                | folder           |
      | connections:delete     | ..               |
      | connections:delete     | ../Main          |
      | connections:delete     | connections.json |
      | connections:accessible | a/b              |
      | connections:accessible | .tmp1            |

  Scenario: A connection a person can no longer reach is reported as inaccessible
    Given the main window invokes "connections:save" with the payload {"workspaceId":"workspace-abc1234567","connection":{"name":"Production","cqlshrc":"","info":{"id":"connection-aaaa111111","datacenter":"dc1"}}}
    When the main window invokes "connections:accessible" with the payload {"workspaceId":"workspace-abc1234567","folder":"Production"}
    Then the returned value is true
    When the main window invokes "connections:accessible" with the payload {"workspaceId":"workspace-abc1234567","folder":"Missing"}
    Then the returned value is false

  Scenario: A stored value that is not a ciphertext is encrypted when the connections are listed
    Given the connection "Old" in the workspace folder "Main" whose list entry holds the password "stored-pass-31" and whose tunnel file holds the passphrase "stored-phrase-9"
    When the main window invokes "connections:list" with the payload {"workspaceId":"workspace-abc1234567"}
    Then 1 connection is listed
    And the "password" secret of the listed connection "Old" opens to "stored-pass-31"
    And the "sshPassphrase" secret of the listed connection "Old" opens to "stored-phrase-9"
    And the answer does not contain "stored-pass-31"
    And no file in the workbench folder contains "stored-pass-31"
    And no file in the workbench folder contains "stored-phrase-9"
    And the file "Main/Old/config/ssh-tunnel.json" in the workspaces root contains "bastion"
    And the keychain entry of the connection "connection-stored0001" holds only ciphertexts

  Scenario: Listing again after the values were encrypted rewrites nothing
    Given the connection "Old" in the workspace folder "Main" whose list entry holds the password "stored-pass-31" and whose tunnel file holds the passphrase "stored-phrase-9"
    And the main window invokes "connections:list" with the payload {"workspaceId":"workspace-abc1234567"}
    And the connection files are noted
    When the main window invokes "connections:list" with the payload {"workspaceId":"workspace-abc1234567"}
    Then the connection files are as they were noted

  Scenario: A keychain value that is not a ciphertext is encrypted when the connections are listed
    Given the connection "Old" in the workspace folder "Main" whose list entry holds the password "stored-pass-31" and whose tunnel file holds the passphrase "stored-phrase-9"
    And the keychain holds the value "plain-token-5" as the "vaultToken" of the connection "connection-stored0001"
    When the main window invokes "connections:list" with the payload {"workspaceId":"workspace-abc1234567"}
    Then the "vaultToken" secret of the listed connection "Old" opens to "plain-token-5"
    And the keychain entry of the connection "connection-stored0001" holds only ciphertexts

  Scenario: Values that cannot be encrypted are neither returned nor lost
    Given the connection "Old" in the workspace folder "Main" whose list entry holds the password "stored-pass-31" and whose tunnel file holds the passphrase "stored-phrase-9"
    And the app's key store is unavailable
    When the main window invokes "connections:list" with the payload {"workspaceId":"workspace-abc1234567"}
    Then 1 connection is listed
    And the listed connection "Old" has no secrets
    And the answer does not contain "stored-pass-31"
    And the answer does not contain "stored-phrase-9"
    When the app's key store is available again
    And the main window invokes "connections:list" with the payload {"workspaceId":"workspace-abc1234567"}
    Then the "password" secret of the listed connection "Old" opens to "stored-pass-31"
    And no file in the workbench folder contains "stored-pass-31"

  Scenario: Saving while the key store is unavailable leaves nothing behind
    Given the app's key store is unavailable
    When the main window invokes "connections:save" with the payload {"workspaceId":"workspace-abc1234567","connection":{"name":"Production","cqlshrc":"","info":{"id":"connection-aaaa111111","datacenter":"dc1","secrets":{"password":"Zq9!hunter-two"}}}}
    Then the call is refused
    And the refusal does not contain "Zq9!hunter-two"
    And the workspace folder "Main/Production" does not exist
    And no file in the workbench folder contains "Zq9!hunter-two"

  Scenario: The workspace list does not hand out what a connection's entry holds
    Given the connection "Old" in the workspace folder "Main" whose list entry holds the password "stored-pass-31" and whose tunnel file holds the passphrase "stored-phrase-9"
    When the main window invokes "workspaces:list"
    Then the call succeeds
    And the answer does not contain "stored-pass-31"

  Scenario Outline: Only the main window may use the connection channels
    When the intro window invokes "<channel>" with the payload {"workspaceId":"workspace-abc1234567","folder":"x"}
    Then the call is refused for this window

    Examples:
      | channel                |
      | connections:list       |
      | connections:delete     |
      | connections:accessible |
