# What the web view can call is part of the security boundary. The manager
# can do more than the bound service (shut down, read host keys), and none of
# that may be reachable from the web view.
Feature: Bound surface of the SSH tunnel service
  As a workbench maintainer
  I want the set of methods the web view can call to be fixed and reviewed
  So that a new method cannot silently widen what a compromised web view can do

  Scenario: The web view can call exactly these four tunnel methods
    Then the SSH tunnel service can be called from the web view only through these methods:
      | Close    |
      | CloseAll |
      | Open     |
      | Status   |

  Scenario: The bound tunnel service inherits nothing
    Then the bound SSH tunnel service embeds nothing
