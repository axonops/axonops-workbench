# A connection can take its username and password from Vault or OpenBao: the
# secret path is read with a token, and the username and password in the answer
# are used for the session. The token is typed in the connect prompt or kept
# encrypted with the connection. A lease handed out with the credentials ends
# when the session closes, when the connect fails, and when a test is done. Not
# the token, the password, the address nor any text of an answer reaches the
# page: failures are fixed texts.
#
# Isolation: each scenario works in its own temporary workbench folder, with its
# own fake cluster and its own Vault stand-in, removed in the After hook.
# Scenarios are parallel-safe.
Feature: Credentials read from Vault or OpenBao
  As a workbench user whose database passwords live in Vault
  I want a connection to read them from there when it opens
  So that no database password is kept on this machine

  Background:
    Given an empty workbench folder
    And a cluster that accepts connections
    And a Vault server that gives the username "v-app-91" and the password "Vp-secret-7731" at the path "database/creds/app" to the token "s.good-token-1"
    And the ipc layer serves the cql channels over that cluster
    And a workspace "Main" exists with the ID "workspace-abc1234567"

  Scenario: A saved connection with its token opens with the credentials from Vault
    Given the main window invokes "connections:save" with the payload {"workspaceId":"workspace-abc1234567","connection":{"name":"Production","cqlshrc":"[connection]\nhostname = db-secret.internal\nport = 9042\n","info":{"id":"connection-aaaa111111","datacenter":"dc1","vault":{"path":"database/creds/app","addr":"{{vault}}","namespace":"","caCert":""},"secrets":{"vaultToken":"s.good-token-1"}}}}
    When the main window sends "pty:create" with the payload {"id":"connection-aaaa111111","workspaceID":"workspace-abc1234567"}
    Then the reply on "pty:connection-status:connection-aaaa111111" has "connected" equal to true
    And the cluster saw the username "v-app-91" and the password "Vp-secret-7731"
    And the Vault server saw the token "s.good-token-1"
    And the reply on "pty:connection-status:connection-aaaa111111" does not contain "Vp-secret-7731"
    And the reply on "pty:connection-status:connection-aaaa111111" does not contain "v-app-91"
    And the reply on "pty:connection-status:connection-aaaa111111" does not contain "s.good-token-1"
    And the Vault server revoked 0 leases

  Scenario: The lease ends when the session is closed
    Given the main window invokes "connections:save" with the payload {"workspaceId":"workspace-abc1234567","connection":{"name":"Production","cqlshrc":"[connection]\nhostname = db-secret.internal\nport = 9042\n","info":{"id":"connection-aaaa111111","datacenter":"dc1","vault":{"path":"database/creds/app","addr":"{{vault}}","namespace":"","caCert":""},"secrets":{"vaultToken":"s.good-token-1"}}}}
    And the main window sends "pty:create" with the payload {"id":"connection-aaaa111111","workspaceID":"workspace-abc1234567"}
    When the main window sends "pty:close" with the payload "connection-aaaa111111"
    Then the Vault server revoked 1 lease

  Scenario: The lease ends when the cluster refuses the credentials
    Given the cluster refuses sessions with an authentication error mentioning "v-app-91 Vp-secret-7731"
    And the main window invokes "connections:save" with the payload {"workspaceId":"workspace-abc1234567","connection":{"name":"Production","cqlshrc":"[connection]\nhostname = db-secret.internal\nport = 9042\n","info":{"id":"connection-aaaa111111","datacenter":"dc1","vault":{"path":"database/creds/app","addr":"{{vault}}","namespace":"","caCert":""},"secrets":{"vaultToken":"s.good-token-1"}}}}
    When the main window sends "pty:create" with the payload {"id":"connection-aaaa111111","workspaceID":"workspace-abc1234567"}
    Then the reply on "pty:connection-status:connection-aaaa111111" has "connected" equal to false
    And the reply on "pty:connection-status:connection-aaaa111111" has "error" equal to "authentication failed [auth]"
    And the Vault server revoked 1 lease

  Scenario: The token typed in the connect prompt is used and not kept
    Given the main window invokes "connections:save" with the payload {"workspaceId":"workspace-abc1234567","connection":{"name":"Production","cqlshrc":"[connection]\nhostname = db-secret.internal\nport = 9042\n","info":{"id":"connection-aaaa111111","datacenter":"dc1","credentials":{"auth":true},"vault":{"path":"database/creds/app","addr":"{{vault}}","namespace":"","caCert":""}}}}
    When the main window sends "pty:create" with the payload {"id":"connection-aaaa111111","workspaceID":"workspace-abc1234567","credentials":{"vaultToken":"s.good-token-1"}}
    Then the reply on "pty:connection-status:connection-aaaa111111" has "connected" equal to true
    And the cluster saw the username "v-app-91" and the password "Vp-secret-7731"
    And the reply on "pty:connection-status:connection-aaaa111111" does not contain "s.good-token-1"
    And no file in the workbench folder contains "s.good-token-1"
    And no file in the workbench folder contains "Vp-secret-7731"

  Scenario: The token is kept encrypted and the page is not given it in the clear
    Given the main window invokes "connections:save" with the payload {"workspaceId":"workspace-abc1234567","connection":{"name":"Production","cqlshrc":"[connection]\nhostname = db-secret.internal\nport = 9042\n","info":{"id":"connection-aaaa111111","datacenter":"dc1","vault":{"path":"database/creds/app","addr":"{{vault}}","namespace":"","caCert":""},"secrets":{"vaultToken":"s.good-token-1"}}}}
    When the main window invokes "connections:list" with the payload {"workspaceId":"workspace-abc1234567"}
    Then 1 connection is listed
    And no file in the workbench folder contains "s.good-token-1"

  Scenario: A saved connection is tested with the credentials from Vault
    Given the main window invokes "connections:save" with the payload {"workspaceId":"workspace-abc1234567","connection":{"name":"Production","cqlshrc":"[connection]\nhostname = db-secret.internal\nport = 9042\n","info":{"id":"connection-aaaa111111","datacenter":"dc1","vault":{"path":"database/creds/app","addr":"{{vault}}","namespace":"","caCert":""},"secrets":{"vaultToken":"s.good-token-1"}}}}
    When the main window sends "pty:test-connection" with the payload {"requestID":"req1","processID":"proc1","workspaceID":"workspace-abc1234567","connectionID":"connection-aaaa111111"}
    Then the reply on "pty:test-connection:req1" has "connected" equal to true
    And the cluster saw the username "v-app-91" and the password "Vp-secret-7731"
    And the reply on "pty:test-connection:req1" does not contain "Vp-secret-7731"
    And the Vault server revoked 1 lease

  Scenario: The dialog tests the Vault settings and the token it shows
    When the main window sends "pty:test-connection" with the payload {"requestID":"req1","processID":"proc1","host":"db.example.com","port":9042,"username":"","password":"","vault":{"path":"database/creds/app","addr":"{{vault}}","namespace":"","caCert":""},"credentials":{"vaultToken":"s.good-token-1"}}
    Then the reply on "pty:test-connection:req1" has "connected" equal to true
    And the cluster saw the username "v-app-91" and the password "Vp-secret-7731"
    And the reply on "pty:test-connection:req1" does not contain "s.good-token-1"
    And the Vault server revoked 1 lease

  Scenario: A token Vault does not accept opens nothing
    When the main window sends "pty:test-connection" with the payload {"requestID":"req1","processID":"proc1","host":"db.example.com","port":9042,"vault":{"path":"database/creds/app","addr":"{{vault}}","namespace":"","caCert":""},"credentials":{"vaultToken":"s.bad-token-9"}}
    Then the reply on "pty:test-connection:req1" has "connected" equal to false
    And the reply on "pty:test-connection:req1" has "error" equal to "Vault refused the token for this path [vault-denied]"
    And the reply on "pty:test-connection:req1" does not contain "s.bad-token-9"
    And the cluster saw no connection attempt

  Scenario: No token is a fixed text
    When the main window sends "pty:test-connection" with the payload {"requestID":"req1","processID":"proc1","host":"db.example.com","port":9042,"vault":{"path":"database/creds/app","addr":"{{vault}}","namespace":"","caCert":""}}
    Then the reply on "pty:test-connection:req1" has "error" equal to "no Vault token was given [vault-token]"
    And the Vault server saw no request
    And the cluster saw no connection attempt

  Scenario: A path with no secret is a fixed text
    When the main window sends "pty:test-connection" with the payload {"requestID":"req1","processID":"proc1","host":"db.example.com","port":9042,"vault":{"path":"database/creds/other","addr":"{{vault}}","namespace":"","caCert":""},"credentials":{"vaultToken":"s.good-token-1"}}
    Then the reply on "pty:test-connection:req1" has "error" equal to "Vault has no secret at this path [vault-not-found]"
    And the reply on "pty:test-connection:req1" does not contain "database/creds/other"
    And the cluster saw no connection attempt

  Scenario Outline: A path that could reach another part of the server is refused before a request is made
    When the main window sends "pty:test-connection" with the payload {"requestID":"req1","processID":"proc1","host":"db.example.com","port":9042,"vault":{"path":"<path>","addr":"{{vault}}","namespace":"","caCert":""},"credentials":{"vaultToken":"s.good-token-1"}}
    Then the reply on "pty:test-connection:req1" has "error" equal to "the Vault settings are not valid [vault-invalid]"
    And the Vault server saw no request
    And the cluster saw no connection attempt

    Examples:
      | path                       |
      | database/../sys/seal       |
      | database//creds/app        |
      | database/creds/app?x=1     |
      | database/creds/app#frag    |

  Scenario: A redirect is not followed
    Given the Vault server redirects every request
    When the main window sends "pty:test-connection" with the payload {"requestID":"req1","processID":"proc1","host":"db.example.com","port":9042,"vault":{"path":"database/creds/app","addr":"{{vault}}","namespace":"","caCert":""},"credentials":{"vaultToken":"s.good-token-1"}}
    Then the reply on "pty:test-connection:req1" has "error" equal to "Vault answered with a redirect, which is not followed [vault-redirect]"
    And the cluster saw no connection attempt

  Scenario: An answer of more than 1 MiB is refused
    Given the Vault server answers with more than 1 MiB
    When the main window sends "pty:test-connection" with the payload {"requestID":"req1","processID":"proc1","host":"db.example.com","port":9042,"vault":{"path":"database/creds/app","addr":"{{vault}}","namespace":"","caCert":""},"credentials":{"vaultToken":"s.good-token-1"}}
    Then the reply on "pty:test-connection:req1" has "connected" equal to false
    And the reply on "pty:test-connection:req1" does not contain "Vp-secret-7731"
    And the cluster saw no connection attempt

  Scenario: Plain http to another machine is refused before a request is made
    When the main window sends "pty:test-connection" with the payload {"requestID":"req1","processID":"proc1","host":"db.example.com","port":9042,"vault":{"path":"database/creds/app","addr":"http://vault.example.com:8200","namespace":"","caCert":""},"credentials":{"vaultToken":"s.good-token-1"}}
    Then the reply on "pty:test-connection:req1" has "error" equal to "the Vault settings are not valid [vault-invalid]"
    And the reply on "pty:test-connection:req1" does not contain "vault.example.com"
    And the cluster saw no connection attempt

  Scenario: Vault settings that are not an object are refused
    When the main window sends "pty:test-connection" with the payload {"requestID":"req1","processID":"proc1","host":"db.example.com","port":9042,"vault":true}
    Then the reply on "pty:test-connection:req1" has "error" equal to "the connection settings are not valid [invalid]"
    And the cluster saw no connection attempt

  Scenario: A server with a certificate nobody vouches for is not given the token
    Given the Vault server uses a private certificate
    When the main window sends "pty:test-connection" with the payload {"requestID":"req1","processID":"proc1","host":"db.example.com","port":9042,"vault":{"path":"database/creds/app","addr":"{{vault}}","namespace":"","caCert":""},"credentials":{"vaultToken":"s.good-token-1"}}
    Then the reply on "pty:test-connection:req1" has "error" equal to "the Vault server's certificate was not accepted [vault-tls]"
    And the Vault server saw no request
    And the cluster saw no connection attempt

  Scenario: The CA certificate of a connection saved by the Electron app is read from its path
    Given the Vault server uses a private certificate
    And a file "{{picked:vault-ca.pem}}" holds the certificate of the Vault server
    And the main window invokes "connections:save" with the payload {"workspaceId":"workspace-abc1234567","connection":{"name":"Production","cqlshrc":"[connection]\nhostname = db-secret.internal\nport = 9042\n","info":{"id":"connection-aaaa111111","datacenter":"dc1","vault":{"path":"database/creds/app","addr":"{{vault}}","namespace":"","caCert":"{{picked:vault-ca.pem}}"},"secrets":{"vaultToken":"s.good-token-1"}}}}
    When the main window sends "pty:create" with the payload {"id":"connection-aaaa111111","workspaceID":"workspace-abc1234567"}
    Then the reply on "pty:connection-status:connection-aaaa111111" has "connected" equal to true
    And the cluster saw the username "v-app-91" and the password "Vp-secret-7731"
    And the reply on "pty:connection-status:connection-aaaa111111" does not contain "vault-ca.pem"
