# The variables of Settings are written into a saved connection as ${NAME}
# placeholders. They are expanded where the connection is used, from the
# manifest and the values kept in the keychain, for the connection's own
# workspace. Expansion is one pass, so a value that holds a placeholder is used
# as it is. A placeholder with no variable is a clear answer that names the
# placeholder and nothing else; no value appears in any answer.
#
# Isolation: each scenario works in its own temporary workbench folder with its
# own keychain and fake cluster, removed in the After hook. Scenarios are
# parallel-safe.
Feature: Variables in saved connections
  As a workbench user
  I want ${NAME} placeholders in my connections to be filled in from my variables
  So that a connection can be shared without its host or credentials

  Background:
    Given an empty workbench folder
    And a cluster that accepts connections
    And the ipc layer serves the cql channels over that cluster
    And a workspace "Main" exists with the ID "workspace-abc1234567"
    And the saved variables are:
      | name    | scope                | value                  |
      | db_host | workspace-abc1234567 | db-from-var.internal   |
      | db_port | workspace-all        | 9242                   |
      | db_user | workspace-all        | var-user-1             |
      | other   | workspace-zzz0000000 | OTHER-WORKSPACE-VALUE  |
      | chain   | workspace-all        | ${db_host}             |
      | deep    | workspace-all        | ${chain}               |
      | loop_a  | workspace-all        | ${loop_b}              |
      | loop_b  | workspace-all        | ${loop_a}              |

  Scenario: The host and port of the cqlsh.rc are expanded when connecting
    Given the main window invokes "connections:save" with the payload {"workspaceId":"workspace-abc1234567","connection":{"name":"Shared","cqlshrc":"[connection]\nhostname = ${db_host}\nport = ${db_port}\n","info":{"id":"connection-aaaa111111","datacenter":"dc1"}}}
    When the main window sends "pty:create" with the payload {"id":"connection-aaaa111111","workspaceID":"workspace-abc1234567"}
    Then the reply on "pty:connection-status:connection-aaaa111111" has "connected" equal to true
    And the cluster was contacted at host "db-from-var.internal" on port 9242

  Scenario: The test of a saved connection expands them too
    Given the main window invokes "connections:save" with the payload {"workspaceId":"workspace-abc1234567","connection":{"name":"Shared","cqlshrc":"[connection]\nhostname = ${db_host}\nport = ${db_port}\n","info":{"id":"connection-aaaa111111","datacenter":"dc1"}}}
    When the main window sends "pty:test-connection" with the payload {"requestID":"req1","processID":"proc1","workspaceID":"workspace-abc1234567","connectionID":"connection-aaaa111111"}
    Then the reply on "pty:test-connection:req1" has "connected" equal to true
    And the cluster was contacted at host "db-from-var.internal" on port 9242

  Scenario: The host typed in the dialog may be a variable
    When the main window sends "pty:test-connection" with the payload {"requestID":"req1","processID":"proc1","host":"${db_host}","port":9042,"workspaceID":"workspace-abc1234567","username":"u","password":"p"}
    Then the reply on "pty:test-connection:req1" has "connected" equal to true
    And the cluster was contacted at host "db-from-var.internal" on port 9042

  Scenario: Saved credentials are expanded and a password may hold a dollar sign
    Given the main window invokes "connections:save" with the payload {"workspaceId":"workspace-abc1234567","connection":{"name":"Shared","cqlshrc":"[connection]\nhostname = db.internal\n","info":{"id":"connection-aaaa111111","datacenter":"dc1","secrets":{"username":"${db_user}","password":"pa${ss${nope}word"}}}}
    When the main window sends "pty:create" with the payload {"id":"connection-aaaa111111","workspaceID":"workspace-abc1234567"}
    Then the reply on "pty:connection-status:connection-aaaa111111" has "connected" equal to true
    And the cluster saw the username "var-user-1" and the password "pa${ss${nope}word"

  Scenario: Typed credentials are used as typed
    Given the main window invokes "connections:save" with the payload {"workspaceId":"workspace-abc1234567","connection":{"name":"Shared","cqlshrc":"[connection]\nhostname = db.internal\n","info":{"id":"connection-aaaa111111","datacenter":"dc1","credentials":{"auth":true}}}}
    When the main window sends "pty:create" with the payload {"id":"connection-aaaa111111","workspaceID":"workspace-abc1234567","credentials":{"username":"${db_user}","password":"${db_user}"}}
    Then the cluster saw the username "${db_user}" and the password "${db_user}"

  Scenario: A value that holds a placeholder has it resolved first
    Given the main window invokes "connections:save" with the payload {"workspaceId":"workspace-abc1234567","connection":{"name":"Shared","cqlshrc":"[connection]\nhostname = ${deep}\n","info":{"id":"connection-aaaa111111","datacenter":"dc1"}}}
    When the main window sends "pty:create" with the payload {"id":"connection-aaaa111111","workspaceID":"workspace-abc1234567"}
    Then the cluster was contacted at host "db-from-var.internal" on port 9042

  Scenario: Variables that refer to each other in a circle are left as written
    Given the main window invokes "connections:save" with the payload {"workspaceId":"workspace-abc1234567","connection":{"name":"Shared","cqlshrc":"[connection]\nhostname = ${loop_a}\n","info":{"id":"connection-aaaa111111","datacenter":"dc1"}}}
    When the main window sends "pty:create" with the payload {"id":"connection-aaaa111111","workspaceID":"workspace-abc1234567"}
    Then the reply on "pty:connection-status:connection-aaaa111111" has "connected" equal to false
    And the cluster saw no connection attempt

  Scenario Outline: A placeholder that names no variable of the workspace is a clear answer
    Given the main window invokes "connections:save" with the payload {"workspaceId":"workspace-abc1234567","connection":{"name":"Shared","cqlshrc":"[connection]\nhostname = <host>\n","info":{"id":"connection-aaaa111111","datacenter":"dc1"}}}
    When the main window sends "pty:create" with the payload {"id":"connection-aaaa111111","workspaceID":"workspace-abc1234567"}
    Then the reply on "pty:connection-status:connection-aaaa111111" has "connected" equal to false
    And the reply on "pty:connection-status:connection-aaaa111111" has "error" equal to "<error>"
    And the reply on "pty:connection-status:connection-aaaa111111" does not contain "db-from-var.internal"
    And the reply on "pty:connection-status:connection-aaaa111111" does not contain "OTHER-WORKSPACE-VALUE"
    And the cluster saw no connection attempt

    Examples:
      | host                | error                                                                                |
      | ${missing}          | the connection uses the variable missing, which is not defined for its workspace [variable] |
      | ${other}            | the connection uses the variable other, which is not defined for its workspace [variable] |
      | a.${db_host}.${nope} | the connection uses the variable nope, which is not defined for its workspace [variable] |

  Scenario Outline: Saved variables that cannot be read are a fixed text
    Given the saved variables manifest is the text "<manifest>" and the values are the text "<values>"
    And the main window invokes "connections:save" with the payload {"workspaceId":"workspace-abc1234567","connection":{"name":"Shared","cqlshrc":"[connection]\nhostname = ${db_host}\n","info":{"id":"connection-aaaa111111","datacenter":"dc1"}}}
    When the main window sends "pty:create" with the payload {"id":"connection-aaaa111111","workspaceID":"workspace-abc1234567"}
    Then the reply on "pty:connection-status:connection-aaaa111111" has "error" equal to "the saved variables could not be read [variables]"
    And the reply on "pty:connection-status:connection-aaaa111111" does not contain "SECRETVALUE"
    And the cluster saw no connection attempt

    Examples:
      | manifest                                                    | values                                                                                      |
      | {                                                           | []                                                                                          |
      | [{'name':'db_host','scope':['workspace-all']}]      | [{'name':'db_host','scope':['workspace-all'],'value':7}]                          |
      | [{'name':'db_host','scope':'workspace-all'}]        | [{'name':'db_host','scope':['workspace-all'],'value':'SECRETVALUE'}]            |
      | {'name':'db_host'}                                      | []                                                                                          |

  Scenario: A connection without placeholders does not touch the variables
    Given the saved variables manifest is the text "not json" and the values are the text "not json"
    And the main window invokes "connections:save" with the payload {"workspaceId":"workspace-abc1234567","connection":{"name":"Plain","cqlshrc":"[connection]\nhostname = db.internal\n","info":{"id":"connection-aaaa111111","datacenter":"dc1"}}}
    When the main window sends "pty:create" with the payload {"id":"connection-aaaa111111","workspaceID":"workspace-abc1234567"}
    Then the reply on "pty:connection-status:connection-aaaa111111" has "connected" equal to true

  Scenario: Too many placeholders in one value are refused
    Given the main window invokes "connections:save" with the payload {"workspaceId":"workspace-abc1234567","connection":{"name":"Shared","cqlshrc":"[connection]\nhostname = {{placeholders:300}}\n","info":{"id":"connection-aaaa111111","datacenter":"dc1"}}}
    When the main window sends "pty:create" with the payload {"id":"connection-aaaa111111","workspaceID":"workspace-abc1234567"}
    Then the reply on "pty:connection-status:connection-aaaa111111" has "connected" equal to false
    And the reply on "pty:connection-status:connection-aaaa111111" has "error" equal to "the connection settings are too large once variables are applied [variables]"
    And the cluster saw no connection attempt
