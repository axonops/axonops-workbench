# The SSH server's identity is pinned on first use: the first host key a
# host:port shows is stored, the same key is accepted afterwards, and a
# different key is refused as a possible impersonation. Keys live in a
# known-hosts file inside the app's own folder, readable by its owner only.
#
# The key is stored only after the handshake and sign-in succeed, so a server
# that refuses the credentials is not pinned. A re-keyed server is recovered by
# removing its line from the file by hand; no call from the web view forgets a key.
#
# The file holds at most 4096 entries. A line that cannot be read is never
# trusted and never dropped: connecting to the host it names fails closed, and
# the line stays as it was when the file is rewritten for other hosts.
#
# Isolation: each scenario keeps its known-hosts file below its own temporary
# folder; nothing touches the real app folder.
Feature: SSH server host key pinning
  As a workbench user
  I want to be warned when an SSH server's identity changes
  So that my password is not handed to an impersonator

  Background:
    Given an empty workbench folder
    And a destination service that echoes what it receives
    And an SSH server in front of the destination
    And the SSH server accepts the password "correct horse"
    And I sign in with the password "correct horse"
    And host keys are kept in a known hosts file

  Scenario: The first key a server shows is stored
    When I open the tunnel
    Then the operation succeeds
    And the known hosts file holds exactly 1 key for the SSH server
    And the known hosts file is readable and writable by its owner only

  Scenario: The same key is accepted again
    Given I open the tunnel
    And I close the tunnel
    When I open the tunnel
    Then the operation succeeds
    And the known hosts file holds exactly 1 key for the SSH server

  Scenario: A different key is refused and not stored
    Given I open the tunnel
    And I close the tunnel
    And the SSH server shows a different host key
    When I open the tunnel
    Then the operation fails with a changed host key error
    And no tunnel was created
    And the known hosts file holds exactly 1 key for the SSH server

  Scenario: A server that no longer offers the stored key type is refused
    Given I open the tunnel
    And I close the tunnel
    And the SSH server shows only a host key of another type
    When I open the tunnel
    Then the operation fails with a changed host key error

  Scenario: A server with several host keys keeps being accepted
    Given the SSH server has host keys of three types
    And I open the tunnel
    And I close the tunnel
    When I open the tunnel
    Then the operation succeeds
    And the known hosts file holds exactly 1 key for the SSH server

  Scenario: Simultaneous first connections store one key
    When I open 6 tunnels at the same time
    Then the operation succeeds
    And the known hosts file holds exactly 1 key for the SSH server

  Scenario Outline: A damaged line for the server stops the connection
    Given the known hosts file has a damaged line for the SSH server: <damage>
    When I open the tunnel
    Then the operation fails with a host key store error
    And no tunnel was created
    And the known hosts file holds 1 entry in all
    And the known hosts file still holds that damaged line

    Examples:
      | damage                                  |
      | a key that is not valid base64          |
      | only two fields                         |
      | a key that is cut short                 |
      | a key type that does not match its key  |
      | four fields                             |

  Scenario: A damaged line does not hide a valid entry
    Given the known hosts file already trusts another key for the SSH server
    And the known hosts file has a damaged line for the SSH server: a key that is not valid base64
    When I open the tunnel
    Then the operation fails with a host key store error
    And the known hosts file holds 2 entries in all

  Scenario: A damaged line for another server is kept untouched
    Given the known hosts file has a damaged line for another server
    When I open the tunnel
    Then the operation succeeds
    And the known hosts file holds exactly 1 key for the SSH server
    And the known hosts file holds 2 entries in all
    And the known hosts file still holds that damaged line

  Scenario: A server that refuses the credentials is not pinned
    Given I sign in with the password "wrong horse"
    When I open the tunnel
    Then the operation fails with an authentication error
    And the known hosts file holds exactly 0 keys for the SSH server

  Scenario: A server is pinned once the sign-in works after a refusal
    Given I sign in with the password "wrong horse"
    And I open the tunnel
    And I sign in with the password "correct horse"
    When I open the tunnel
    Then the operation succeeds
    And the known hosts file holds exactly 1 key for the SSH server

  Scenario: A re-keyed server is accepted after its line is removed
    Given I open the tunnel
    And I close the tunnel
    And the SSH server shows a different host key
    And I open the tunnel
    And the SSH server's line is removed from the known hosts file
    When I open the tunnel
    Then the operation succeeds
    And the known hosts file holds exactly 1 key for the SSH server

  Scenario: Other servers' entries are kept when a key is stored
    Given the known hosts file already holds 3 entries for other servers
    When I open the tunnel
    Then the operation succeeds
    And the known hosts file holds 4 entries in all

  Scenario: A known-hosts file that cannot be read stops the connection
    Given the known hosts file is a folder instead of a file
    When I open the tunnel
    Then the operation fails with a host key store error
    And no tunnel was created

  Scenario: The known-hosts file can hold 4096 entries
    Given the known hosts file already holds 4095 entries for other servers
    When I open the tunnel
    Then the operation succeeds
    And the known hosts file holds 4096 entries in all

  Scenario: A full known-hosts file refuses to trust a new server
    Given the known hosts file already holds 4096 entries for other servers
    When I open the tunnel
    Then the operation fails with a host key store error
    And no tunnel was created
    And the known hosts file holds 4096 entries in all

  Scenario: A full known-hosts file still accepts a server it already knows
    Given I open the tunnel
    And I close the tunnel
    And the known hosts file is filled to 4096 entries with other servers
    When I open the tunnel
    Then the operation succeeds
