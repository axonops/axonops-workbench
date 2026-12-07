# A request is checked before anything touches the network, so a malformed
# one never reaches the SSH server. Ports are numbers: the web view sends
# JSON, and a number written as text is refused when the request is decoded,
# before the service is called. Leaving the destination address empty selects
# 127.0.0.1. Leaving the SSH port at 0 selects port 22, which cannot be
# observed here without binding port 22, so that default is not exercised.
#
# Isolation: servers live on 127.0.0.1 and are stopped by the After hook.
Feature: SSH tunnel request validation
  As a workbench user
  I want a malformed tunnel request to be rejected up front
  So that nothing odd is ever sent to the SSH server

  Background:
    Given an empty workbench folder
    And a destination service that echoes what it receives
    And an SSH server in front of the destination
    And the SSH server accepts the password "correct horse"
    And I sign in with the password "correct horse"

  Scenario Outline: A text field that is empty or malformed is rejected
    Given I ask for a tunnel whose <field> is <value>
    When I open the tunnel
    Then the operation fails with a rejected request error
    And the SSH server saw no connection attempt

    Examples:
      | field               | value                    |
      | host                | empty                    |
      | host                | containing a space       |
      | host                | containing a line break  |
      | host                | of 254 characters        |
      | destination address | containing a space       |
      | destination address | of 254 characters        |
      | username            | empty                    |
      | username            | containing a NUL byte    |
      | username            | containing a line break  |
      | username            | of 129 characters        |
      | password            | of 4097 characters       |
      | password            | containing a NUL byte    |
      | passphrase          | of 4097 characters       |
      | passphrase          | containing a NUL byte    |
      | private key         | of 65537 characters      |

  Scenario Outline: A port outside 1 to 65535 is rejected
    Given I ask for a tunnel whose <field> is <port>
    When I open the tunnel
    Then the operation fails with a rejected request error
    And the SSH server saw no connection attempt

    Examples:
      | field            | port   |
      | SSH port         | -1     |
      | SSH port         | 65536  |
      | SSH port         | 70000  |
      | destination port | 0      |
      | destination port | -1     |
      | destination port | 65536  |

  Scenario: A request with no credentials is rejected
    Given I ask for a tunnel with no credentials
    When I open the tunnel
    Then the operation fails with a rejected request error
    And the SSH server saw no connection attempt

  Scenario: A request with both a private key and a key grant is rejected
    Given I ask for a tunnel with both a private key and a key grant
    When I open the tunnel
    Then the operation fails with a rejected request error
    And the SSH server saw no connection attempt

  Scenario: A port sent as a number is understood
    When the web view sends the SSH port as the number 2222
    Then the operation succeeds
    And the decoded request has SSH port 2222

  Scenario Outline: A port sent as text is refused when the request is decoded
    When the web view sends the <field> as the text "<text>"
    Then the request is refused before it reaches the service

    Examples:
      | field            | text  |
      | SSH port         | 22    |
      | SSH port         | 2222  |
      | destination port | 9042  |

  Scenario: An empty destination address means this machine as the SSH server sees it
    Given I ask for a tunnel whose destination address is empty
    When I open the tunnel
    Then the operation succeeds
    And data sent through the tunnel's local port comes back from the destination
