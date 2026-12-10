# Whatever goes wrong, the web view receives a bare error that names only the
# kind of failure. It never carries the password, the passphrase, the private
# key, a grant token, the SSH host, its port or the user name, because library
# error text can include all of them. The session log gets short fixed lines
# with the same property.
#
# Isolation: servers live on 127.0.0.1 and are stopped by the After hook; the
# session log is an in-memory recorder per scenario.
Feature: SSH tunnels keep secrets and addresses out of errors and logs
  As a workbench user
  I want my credentials and server details to stay out of error messages and logs
  So that a screenshot or a log file does not leak them

  Background:
    Given an empty workbench folder
    And a destination service that echoes what it receives
    And an SSH server in front of the destination
    And the SSH server accepts the password "correct horse"
    And the files service is connected
    And the session log is recorded

  Scenario Outline: A failure is a bare error that reveals nothing
    When I open a tunnel with <problem>
    Then the operation fails with <kind>
    And the error is a bare sentinel
    And the error text mentions none of the secrets, the server address or the user name

    Examples:
      | problem                            | kind                          |
      | a wrong password                   | an authentication error       |
      | an SSH server that is not listening | a connection error            |
      | a destination that refuses         | a destination unreachable error |
      | text that is not a private key     | a private key error           |
      | a wrong passphrase                 | a private key error           |
      | a key grant that was never issued  | a key grant error             |
      | a changed host key                 | a changed host key error      |
      | a malformed request                | a rejected request error      |

  Scenario: The session log never holds secrets or addresses
    Given I sign in with the password "correct horse"
    And I open the tunnel
    And I sign in with the password "wrong horse"
    And I open the tunnel
    When I close all tunnels
    Then the session log has lines
    And no session log line mentions the secrets, the server address or the user name

  Scenario: The session log never holds key material, passphrases or grants
    Given the SSH server accepts the key pair "alice"
    And I sign in with the key pair "alice" protected by the passphrase "open sesame"
    And I open the tunnel
    And I sign in with the key pair "alice" protected by the passphrase "open sesame" but give the passphrase "close sesame"
    And I open the tunnel
    And I sign in with the key pair "alice" picked in a file dialog
    And I open the tunnel
    And I open the tunnel
    And I sign in with text that is not a private key
    And I open the tunnel
    When I close all tunnels
    Then the session log has lines
    And no session log line mentions the secrets, the server address or the user name
