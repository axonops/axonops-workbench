# A connection saved by the Electron app keeps the path of its SSH key file,
# not the key. The path is read from the saved connection when the connection
# is tested or opened, if it is a plain absolute path to a small key file of
# the user outside the workbench's data folders. The content is then kept
# encrypted like a key picked in this build, and the path is not needed again.
#
# Isolation: each scenario works in its own temporary workbench folder and
# folder of picked files, with its own fake cluster and SSH server, removed in
# the After hook. Scenarios are parallel-safe.
Feature: SSH key files saved as paths by an earlier version
  As a workbench user who upgraded
  I want my saved connections that use an SSH key file to keep working
  So that I do not have to select every key again

  Background:
    Given an empty workbench folder
    And a destination service that echoes what it receives
    And an SSH server in front of the destination
    And the SSH server accepts the key pair "legacy"
    And a cluster that accepts connections
    And the ipc layer serves the cql channels over that cluster and a tunnel manager
    And a workspace "Main" exists with the ID "workspace-abc1234567"

  Scenario: A key saved as a path opens the tunnel and is kept encrypted
    Given a file "{{picked:id_ed25519}}" holds the private key of the key pair "legacy"
    And the main window invokes "connections:save" with the payload {"workspaceId":"workspace-abc1234567","connection":{"name":"Bastion","cqlshrc":"[connection]\nhostname = db.internal\nport = 9042\n","info":{"id":"connection-aaaa111111","datacenter":"dc1","secrets":{"sshUsername":"tunneler"}},"ssh":{"host":"127.0.0.1","port":{{ssh-port}},"dstAddr":"{{echo-host}}","dstPort":{{echo-port}}}}}
    And the saved connection "connection-aaaa111111" holds the SSH key path "{{picked:id_ed25519}}"
    When the main window sends "pty:create" with the payload {"id":"connection-aaaa111111","workspaceID":"workspace-abc1234567"}
    Then the reply on "pty:connection-status:connection-aaaa111111" has "connected" equal to true
    And the cluster was contacted through a local tunnel
    And the reply on "pty:connection-status:connection-aaaa111111" does not contain "id_ed25519"
    And no file of the workbench holds a private key

  Scenario: Once kept, the key no longer needs the file
    Given a file "{{picked:id_ed25519}}" holds the private key of the key pair "legacy"
    And the main window invokes "connections:save" with the payload {"workspaceId":"workspace-abc1234567","connection":{"name":"Bastion","cqlshrc":"[connection]\nhostname = db.internal\nport = 9042\n","info":{"id":"connection-aaaa111111","datacenter":"dc1","secrets":{"sshUsername":"tunneler"}},"ssh":{"host":"127.0.0.1","port":{{ssh-port}},"dstAddr":"{{echo-host}}","dstPort":{{echo-port}}}}}
    And the saved connection "connection-aaaa111111" holds the SSH key path "{{picked:id_ed25519}}"
    And the main window sends "pty:create" with the payload {"id":"connection-aaaa111111","workspaceID":"workspace-abc1234567"}
    And the file "{{picked:id_ed25519}}" is removed
    When the main window sends "pty:create" with the payload {"id":"connection-aaaa111111","workspaceID":"workspace-abc1234567"}
    Then the reply on "pty:connection-status:connection-aaaa111111" has "connected" equal to true

  Scenario: The saved connection is tested with the key from its file
    Given a file "{{picked:id_ed25519}}" holds the private key of the key pair "legacy"
    And the main window invokes "connections:save" with the payload {"workspaceId":"workspace-abc1234567","connection":{"name":"Bastion","cqlshrc":"[connection]\nhostname = db.internal\nport = 9042\n","info":{"id":"connection-aaaa111111","datacenter":"dc1","secrets":{"sshUsername":"tunneler"}},"ssh":{"host":"127.0.0.1","port":{{ssh-port}},"dstAddr":"{{echo-host}}","dstPort":{{echo-port}}}}}
    And the saved connection "connection-aaaa111111" holds the SSH key path "{{picked:id_ed25519}}"
    When the main window sends "pty:test-connection" with the payload {"requestID":"req1","processID":"proc1","workspaceID":"workspace-abc1234567","connectionID":"connection-aaaa111111"}
    Then the reply on "pty:test-connection:req1" has "connected" equal to true

  Scenario: A key file that is gone is a clear answer and nothing is opened
    Given the main window invokes "connections:save" with the payload {"workspaceId":"workspace-abc1234567","connection":{"name":"Bastion","cqlshrc":"[connection]\nhostname = db.internal\nport = 9042\n","info":{"id":"connection-aaaa111111","datacenter":"dc1","secrets":{"sshUsername":"tunneler"}},"ssh":{"host":"127.0.0.1","port":{{ssh-port}},"dstAddr":"{{echo-host}}","dstPort":{{echo-port}}}}}
    And the saved connection "connection-aaaa111111" holds the SSH key path "{{picked:missing_key}}"
    When the main window sends "pty:create" with the payload {"id":"connection-aaaa111111","workspaceID":"workspace-abc1234567"}
    Then the reply on "pty:connection-status:connection-aaaa111111" has "connected" equal to false
    And the reply on "pty:connection-status:connection-aaaa111111" has "error" equal to "a key or certificate file saved with the connection was not found, select it again [file-missing]"
    And the reply on "pty:connection-status:connection-aaaa111111" does not contain "missing_key"
    And the cluster saw no connection attempt

  Scenario Outline: A path that may not be read is refused with a fixed text
    Given a file "{{picked:real_key}}" holds the private key of the key pair "legacy"
    And <setup>
    And the main window invokes "connections:save" with the payload {"workspaceId":"workspace-abc1234567","connection":{"name":"Bastion","cqlshrc":"[connection]\nhostname = db.internal\nport = 9042\n","info":{"id":"connection-aaaa111111","datacenter":"dc1","secrets":{"sshUsername":"tunneler"}},"ssh":{"host":"127.0.0.1","port":{{ssh-port}},"dstAddr":"{{echo-host}}","dstPort":{{echo-port}}}}}
    And the saved connection "connection-aaaa111111" holds the SSH key path "<path>"
    When the main window sends "pty:create" with the payload {"id":"connection-aaaa111111","workspaceID":"workspace-abc1234567"}
    Then the reply on "pty:connection-status:connection-aaaa111111" has "connected" equal to false
    And the reply on "pty:connection-status:connection-aaaa111111" has "error" equal to "<error>"
    And the cluster saw no connection attempt

    Examples:
      | setup                                                                       | path                                      | error                                                                                                  |
      | "{{picked:link_key}}" is a symbolic link to "{{picked:real_key}}"           | {{picked:link_key}}                       | a key or certificate file saved with the connection cannot be used, select it again [file]             |
      | a file "{{root:workspaces}}/inside_key" holds the private key of the key pair "legacy" | {{root:workspaces}}/inside_key | a key or certificate file saved with the connection cannot be used, select it again [file]             |
      | a file "{{picked:notes.txt}}" holds the text "not a key"                    | {{picked:notes.txt}}                      | a key or certificate file saved with the connection cannot be used, select it again [file]             |
      | a file "{{picked:big_key}}" holds 70000 bytes of key text                   | {{picked:big_key}}                        | a key or certificate file saved with the connection cannot be used, select it again [file]             |
      | a file "{{picked:cert_not_key}}" holds the TLS certificate "ca-one"         | {{picked:cert_not_key}}                   | a key or certificate file saved with the connection cannot be used, select it again [file]             |
      | a file "{{picked:real_key}}" holds the private key of the key pair "legacy" | {{picked:sub}}/../real_key                | a key or certificate file saved with the connection cannot be used, select it again [file]             |

  Scenario: A relative path is not read at all
    Given the main window invokes "connections:save" with the payload {"workspaceId":"workspace-abc1234567","connection":{"name":"Bastion","cqlshrc":"[connection]\nhostname = db.internal\nport = 9042\n","info":{"id":"connection-aaaa111111","datacenter":"dc1","secrets":{"sshUsername":"tunneler"}},"ssh":{"host":"127.0.0.1","port":{{ssh-port}},"dstAddr":"{{echo-host}}","dstPort":{{echo-port}}}}}
    And the saved connection "connection-aaaa111111" holds the SSH key path "id_ed25519"
    When the main window sends "pty:create" with the payload {"id":"connection-aaaa111111","workspaceID":"workspace-abc1234567"}
    Then the reply on "pty:connection-status:connection-aaaa111111" has "connected" equal to false
    And the reply on "pty:connection-status:connection-aaaa111111" has "error" equal to "the SSH private key could not be used [ssh-key]"
    And the cluster saw no connection attempt

  Scenario: A key path sent with a request is not read
    Given a file "{{picked:id_ed25519}}" holds the private key of the key pair "legacy"
    And the main window invokes "connections:save" with the payload {"workspaceId":"workspace-abc1234567","connection":{"name":"Bastion","cqlshrc":"[connection]\nhostname = db.internal\nport = 9042\n","info":{"id":"connection-aaaa111111","datacenter":"dc1","secrets":{"sshUsername":"tunneler"}},"ssh":{"host":"127.0.0.1","port":{{ssh-port}},"dstAddr":"{{echo-host}}","dstPort":{{echo-port}}}}}
    When the main window sends "pty:create" with the payload {"id":"connection-aaaa111111","workspaceID":"workspace-abc1234567","files":{"sshKey":"{{picked:id_ed25519}}"}}
    Then the reply on "pty:connection-status:connection-aaaa111111" has "connected" equal to false
    And the cluster saw no connection attempt

  Scenario Outline: A key given as a path is not accepted when a connection is saved
    When the main window invokes "connections:save" with the payload {"workspaceId":"workspace-abc1234567","connection":{"name":"Bastion","cqlshrc":"[connection]\nhostname = db.internal\nport = 9042\n","info":{"id":"connection-aaaa111111","datacenter":"dc1"<secrets>},"ssh":{"host":"127.0.0.1","port":{{ssh-port}},"dstAddr":"{{echo-host}}","dstPort":{{echo-port}}<tunnel>}}}
    Then the call is refused
    And no file in the workbench folder contains "{{picked:id_ed25519}}"

    Examples:
      | secrets                                                          | tunnel                                         |
      | ,"secrets":{"sshPrivatekey":"{{picked:id_ed25519}}"}            |                                                |
      |                                                                  | ,"privatekey":"{{picked:id_ed25519}}"          |
