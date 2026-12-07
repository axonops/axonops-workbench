# The SSH tunnel signs in to the SSH server with a password or a private key.
# A key can be given as text or, as the web view normally does, as a one-time
# grant from a native file dialog. Every refusal reaches the caller as one
# sentinel error, so these scenarios check the kind of failure, never text.
#
# Isolation: each scenario starts its own SSH server and destination service
# on 127.0.0.1 and stops them afterwards; no real network or key is used.
# Safe to run in parallel.
Feature: SSH tunnel authentication
  As a workbench user
  I want to sign in to the SSH server with a password or a private key
  So that I can reach a database that is only visible from the SSH host

  Background:
    Given an empty workbench folder
    And a destination service that echoes what it receives
    And an SSH server in front of the destination

  Scenario: A correct password opens a tunnel
    Given the SSH server accepts the password "correct horse"
    When I sign in with the password "correct horse"
    And I open the tunnel
    Then the operation succeeds
    And the tunnel has a local port and an identifier

  Scenario: A wrong password is refused
    Given the SSH server accepts the password "correct horse"
    When I sign in with the password "wrong horse"
    And I open the tunnel
    Then the operation fails with an authentication error
    And no tunnel was created

  Scenario: A failed sign-in does not keep a tunnel slot
    Given at most 1 tunnel may be open
    And the SSH server accepts the password "correct horse"
    When I sign in with the password "wrong horse"
    And I open the tunnel
    Then the operation fails with an authentication error
    And a tunnel can then be opened through the working SSH server

  Scenario: A private key given as text opens a tunnel
    Given the SSH server accepts the key pair "alice"
    When I sign in with the key pair "alice"
    And I open the tunnel
    Then the operation succeeds
    And data sent through the tunnel's local port comes back from the destination

  Scenario: An encrypted private key opens a tunnel with its passphrase
    Given the SSH server accepts the key pair "alice"
    When I sign in with the key pair "alice" protected by the passphrase "open sesame"
    And I open the tunnel
    Then the operation succeeds
    And data sent through the tunnel's local port comes back from the destination

  Scenario: A private key picked in a file dialog opens a tunnel
    Given the files service is connected
    And the SSH server accepts the key pair "alice"
    When I sign in with the key pair "alice" picked in a file dialog
    And I open the tunnel
    Then the operation succeeds
    And data sent through the tunnel's local port comes back from the destination

  Scenario: An encrypted private key picked in a file dialog opens a tunnel
    Given the files service is connected
    And the SSH server accepts the key pair "alice"
    When I sign in with the key pair "alice" protected by the passphrase "open sesame" picked in a file dialog
    And I open the tunnel
    Then the operation succeeds

  Scenario: A key pair the server does not know is refused
    Given the SSH server accepts the key pair "alice"
    And a key pair "mallory" the server does not know
    When I sign in with the key pair "mallory"
    And I open the tunnel
    Then the operation fails with an authentication error

  Scenario: A wrong passphrase is refused as a key problem
    Given the SSH server accepts the key pair "alice"
    When I sign in with the key pair "alice" protected by the passphrase "open sesame" but give the passphrase "close sesame"
    And I open the tunnel
    Then the operation fails with a private key error
    And the SSH server saw no connection attempt

  Scenario: A missing passphrase is refused as a key problem
    Given the SSH server accepts the key pair "alice"
    When I sign in with the key pair "alice" protected by the passphrase "open sesame" but give no passphrase
    And I open the tunnel
    Then the operation fails with a private key error

  Scenario: Text that is not a private key is refused
    When I sign in with text that is not a private key
    And I open the tunnel
    Then the operation fails with a private key error
    And the SSH server saw no connection attempt

  Scenario: A key grant is good for one use only
    Given the files service is connected
    And the SSH server accepts the key pair "alice"
    When I sign in with the key pair "alice" picked in a file dialog
    And I open the tunnel
    And I open the tunnel
    Then the operation fails with a key grant error

  Scenario: A key grant that was never issued is refused
    Given the files service is connected
    When I sign in with a key grant that was never issued
    And I open the tunnel
    Then the operation fails with a key grant error
    And the SSH server saw no connection attempt

  Scenario: A key grant is refused when no files service is connected
    When I sign in with a key grant that was never issued
    And I open the tunnel
    Then the operation fails with a key grant error

  # Not an error: both methods are offered and the server picks the one it
  # accepts. This pins the behaviour so a change to it is a conscious one.
  Scenario: A password and a private key may be given together
    Given the SSH server accepts the password "correct horse"
    And a key pair "mallory" the server does not know
    When I sign in with the key pair "mallory"
    And I also sign in with the password "correct horse"
    And I open the tunnel
    Then the operation succeeds
