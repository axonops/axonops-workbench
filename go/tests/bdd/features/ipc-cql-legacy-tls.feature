# A connection saved by the Electron app keeps its TLS files as paths in the
# [ssl] part of its cqlsh.rc: certfile (the CA), usercert and userkey. They are
# read when the connection is tested or opened, under the same rules as an SSH
# key file, and kept encrypted so the path is read once. The options ssl and
# validate keep their meaning.
#
# Isolation: each scenario works in its own temporary workbench folder and
# folder of picked files, with its own fake cluster, removed in the After hook.
# Scenarios are parallel-safe.
Feature: TLS files saved as paths by an earlier version
  As a workbench user who upgraded
  I want my saved connections that use TLS files to keep working
  So that I do not have to select every certificate again

  Background:
    Given an empty workbench folder
    And a cluster that accepts connections
    And the ipc layer serves the cql channels over that cluster
    And a workspace "Main" exists with the ID "workspace-abc1234567"
    And a file "{{picked:ca.pem}}" holds the TLS certificate "ca-one"
    And a file "{{picked:client.pem}}" holds the TLS certificate "cert-one"
    And a file "{{picked:client.key}}" holds the TLS key "key-one"

  Scenario: The CA and the client certificate are read from the saved paths
    Given the main window invokes "connections:save" with the payload {"workspaceId":"workspace-abc1234567","connection":{"name":"Secure","cqlshrc":"[connection]\nhostname = db.internal\nport = 9042\n","info":{"id":"connection-aaaa111111","datacenter":"dc1"}}}
    And the cqlsh.rc of the connection "Secure" in the workspace "Main" is "[connection]\nhostname = db.internal\nport = 9142\nssl = true\n\n[ssl]\nvalidate = true\ncertfile = {{picked:ca.pem}}\nusercert = {{picked:client.pem}}\nuserkey = {{picked:client.key}}\n"
    When the main window sends "pty:create" with the payload {"id":"connection-aaaa111111","workspaceID":"workspace-abc1234567"}
    Then the reply on "pty:connection-status:connection-aaaa111111" has "connected" equal to true
    And the cluster was asked to use TLS with host verification
    And the cluster was given the CA certificate "ca-one"
    And the cluster was given the client certificate "cert-one"
    And the cluster was given the client key text "key-one"
    And the reply on "pty:connection-status:connection-aaaa111111" does not contain "ca.pem"

  Scenario: The saved connection is tested with the same files
    Given the main window invokes "connections:save" with the payload {"workspaceId":"workspace-abc1234567","connection":{"name":"Secure","cqlshrc":"[connection]\nhostname = db.internal\nport = 9042\n","info":{"id":"connection-aaaa111111","datacenter":"dc1"}}}
    And the cqlsh.rc of the connection "Secure" in the workspace "Main" is "[connection]\nhostname = db.internal\nport = 9142\nssl = true\n\n[ssl]\nvalidate = true\ncertfile = {{picked:ca.pem}}\nusercert = {{picked:client.pem}}\nuserkey = {{picked:client.key}}\n"
    When the main window sends "pty:test-connection" with the payload {"requestID":"req1","processID":"proc1","workspaceID":"workspace-abc1234567","connectionID":"connection-aaaa111111"}
    Then the reply on "pty:test-connection:req1" has "connected" equal to true
    And the cluster was given the CA certificate "ca-one"
    And the cluster was given the client certificate "cert-one"
    And the cluster was given the client key text "key-one"

  Scenario: The dialog's test of an edited saved connection uses the files too
    Given the main window invokes "connections:save" with the payload {"workspaceId":"workspace-abc1234567","connection":{"name":"Secure","cqlshrc":"[connection]\nhostname = db.internal\nport = 9042\n","info":{"id":"connection-aaaa111111","datacenter":"dc1"}}}
    And the cqlsh.rc of the connection "Secure" in the workspace "Main" is "[connection]\nhostname = db.internal\nport = 9142\nssl = true\n\n[ssl]\nvalidate = false\ncertfile = {{picked:ca.pem}}\n"
    When the main window sends "pty:test-connection" with the payload {"requestID":"req1","processID":"proc1","host":"db.internal","port":9142,"tls":true,"validate":false,"username":"u","password":"p","workspaceID":"workspace-abc1234567","connectionID":"connection-aaaa111111"}
    Then the reply on "pty:test-connection:req1" has "connected" equal to true
    And the cluster was asked to use TLS
    And the cluster was given the CA certificate "ca-one"

  Scenario: The files are kept encrypted and the paths are not needed again
    Given the main window invokes "connections:save" with the payload {"workspaceId":"workspace-abc1234567","connection":{"name":"Secure","cqlshrc":"[connection]\nhostname = db.internal\nport = 9042\n","info":{"id":"connection-aaaa111111","datacenter":"dc1"}}}
    And the cqlsh.rc of the connection "Secure" in the workspace "Main" is "[connection]\nhostname = db.internal\nport = 9142\nssl = true\n\n[ssl]\nvalidate = true\ncertfile = {{picked:ca.pem}}\nusercert = {{picked:client.pem}}\nuserkey = {{picked:client.key}}\n"
    And the main window sends "pty:create" with the payload {"id":"connection-aaaa111111","workspaceID":"workspace-abc1234567"}
    And the file "{{picked:ca.pem}}" is removed
    And the file "{{picked:client.pem}}" is removed
    And the file "{{picked:client.key}}" is removed
    When the main window sends "pty:create" with the payload {"id":"connection-aaaa111111","workspaceID":"workspace-abc1234567"}
    Then the reply on "pty:connection-status:connection-aaaa111111" has "connected" equal to true
    And the cluster was given the CA certificate "ca-one"
    And the cluster was given the client key text "key-one"
    And no file in the workbench folder contains "ca-one"
    And no file in the workbench folder contains "key-one"

  Scenario: Verification off still sends the files
    Given the main window invokes "connections:save" with the payload {"workspaceId":"workspace-abc1234567","connection":{"name":"Secure","cqlshrc":"[connection]\nhostname = db.internal\nport = 9042\n","info":{"id":"connection-aaaa111111","datacenter":"dc1"}}}
    And the cqlsh.rc of the connection "Secure" in the workspace "Main" is "[connection]\nhostname = db.internal\nport = 9142\nssl = true\n\n[ssl]\nvalidate = false\ncertfile = {{picked:ca.pem}}\nusercert = {{picked:client.pem}}\nuserkey = {{picked:client.key}}\n"
    When the main window sends "pty:create" with the payload {"id":"connection-aaaa111111","workspaceID":"workspace-abc1234567"}
    Then the reply on "pty:connection-status:connection-aaaa111111" has "connected" equal to true
    And the cluster was asked to use TLS
    And the cluster was given the CA certificate "ca-one"
    And the cluster was given the client certificate "cert-one"

  Scenario: Without ssl = true the paths are ignored
    Given the main window invokes "connections:save" with the payload {"workspaceId":"workspace-abc1234567","connection":{"name":"Plain","cqlshrc":"[connection]\nhostname = db.internal\nport = 9042\n","info":{"id":"connection-aaaa111111","datacenter":"dc1"}}}
    And the cqlsh.rc of the connection "Plain" in the workspace "Main" is "[connection]\nhostname = db.internal\nport = 9042\nssl = false\n\n[ssl]\ncertfile = {{picked:ca.pem}}\n"
    When the main window sends "pty:create" with the payload {"id":"connection-aaaa111111","workspaceID":"workspace-abc1234567"}
    Then the reply on "pty:connection-status:connection-aaaa111111" has "connected" equal to true
    And the cluster was not asked to use TLS

  Scenario: A CA file that is gone is a clear answer and the cluster is not contacted
    Given the file "{{picked:ca.pem}}" is removed
    And the main window invokes "connections:save" with the payload {"workspaceId":"workspace-abc1234567","connection":{"name":"Secure","cqlshrc":"[connection]\nhostname = db.internal\nport = 9042\n","info":{"id":"connection-aaaa111111","datacenter":"dc1"}}}
    And the cqlsh.rc of the connection "Secure" in the workspace "Main" is "[connection]\nhostname = db.internal\nport = 9142\nssl = true\n\n[ssl]\ncertfile = {{picked:ca.pem}}\n"
    When the main window sends "pty:create" with the payload {"id":"connection-aaaa111111","workspaceID":"workspace-abc1234567"}
    Then the reply on "pty:connection-status:connection-aaaa111111" has "connected" equal to false
    And the reply on "pty:connection-status:connection-aaaa111111" has "error" equal to "a key or certificate file saved with the connection was not found, select it again [file-missing]"
    And the reply on "pty:connection-status:connection-aaaa111111" does not contain "ca.pem"
    And the cluster saw no connection attempt

  Scenario: A client certificate without its key is refused
    Given the main window invokes "connections:save" with the payload {"workspaceId":"workspace-abc1234567","connection":{"name":"Secure","cqlshrc":"[connection]\nhostname = db.internal\nport = 9042\n","info":{"id":"connection-aaaa111111","datacenter":"dc1"}}}
    And the cqlsh.rc of the connection "Secure" in the workspace "Main" is "[connection]\nhostname = db.internal\nport = 9142\nssl = true\n\n[ssl]\nusercert = {{picked:client.pem}}\n"
    When the main window sends "pty:create" with the payload {"id":"connection-aaaa111111","workspaceID":"workspace-abc1234567"}
    Then the reply on "pty:connection-status:connection-aaaa111111" has "connected" equal to false
    And the cluster saw no connection attempt

  Scenario Outline: A path that may not be read is refused with a fixed text
    Given <setup>
    And the main window invokes "connections:save" with the payload {"workspaceId":"workspace-abc1234567","connection":{"name":"Secure","cqlshrc":"[connection]\nhostname = db.internal\nport = 9042\n","info":{"id":"connection-aaaa111111","datacenter":"dc1"}}}
    And the cqlsh.rc of the connection "Secure" in the workspace "Main" is "[connection]\nhostname = db.internal\nport = 9142\nssl = true\n\n[ssl]\ncertfile = <path>\n"
    When the main window sends "pty:create" with the payload {"id":"connection-aaaa111111","workspaceID":"workspace-abc1234567"}
    Then the reply on "pty:connection-status:connection-aaaa111111" has "connected" equal to false
    And the reply on "pty:connection-status:connection-aaaa111111" has "error" equal to "a key or certificate file saved with the connection cannot be used, select it again [file]"
    And the cluster saw no connection attempt

    Examples:
      | setup                                                                | path                                        |
      | "{{picked:link.pem}}" is a symbolic link to "{{picked:ca.pem}}"      | {{picked:link.pem}}                         |
      | a file "{{root:workspaces}}/ca.pem" holds the TLS certificate "ca-x" | {{root:workspaces}}/ca.pem                  |
      | a file "{{picked:notes.txt}}" holds the text "just words"            | {{picked:notes.txt}}                        |
      | a file "{{picked:big.pem}}" holds 1100000 bytes of key text            | {{picked:big.pem}}                          |
      | a file "{{picked:key_as_ca.pem}}" holds the TLS key "key-two"        | {{picked:key_as_ca.pem}}                    |

  Scenario: A name that is not a path is left alone
    Given the main window invokes "connections:save" with the payload {"workspaceId":"workspace-abc1234567","connection":{"name":"Named","cqlshrc":"[connection]\nhostname = db.internal\nport = 9042\n","info":{"id":"connection-aaaa111111","datacenter":"dc1"}}}
    And the cqlsh.rc of the connection "Named" in the workspace "Main" is "[connection]\nhostname = db.internal\nport = 9142\nssl = true\n\n[ssl]\nvalidate = false\ncertfile = ca.pem\n"
    When the main window sends "pty:create" with the payload {"id":"connection-aaaa111111","workspaceID":"workspace-abc1234567"}
    Then the reply on "pty:connection-status:connection-aaaa111111" has "connected" equal to true
    And the cluster was asked to use TLS

  Scenario: A TLS file path sent with a test request is not accepted
    When the main window sends "pty:test-connection" with the payload {"requestID":"req1","processID":"proc1","host":"db.internal","port":9142,"tls":true,"certfile":"{{picked:ca.pem}}"}
    Then the reply on "pty:test-connection:req1" has "connected" equal to false
    And the cluster saw no connection attempt
