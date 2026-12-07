# What the web view can call is part of the security boundary. The manager
# can do more than the bound service (shut down), and none of that may be
# reachable from the web view. No method takes a path, a command or a free
# argument for the containers tool.
Feature: Bound surface of the local cluster service
  As a workbench maintainer
  I want the set of methods the web view can call to be fixed and reviewed
  So that a new method cannot silently widen what a compromised web view can do

  Scenario: The web view can call exactly these local cluster methods
    Then the local cluster service can be called from the web view only through these methods:
      | Cancel    |
      | Check     |
      | Create    |
      | Delete    |
      | IsRunning |
      | Ports     |
      | Projects  |
      | Start     |
      | Stop      |

  Scenario: Every bound method takes a context first and returns an error last
    Then every bound local cluster method takes a context first and returns an error last

  Scenario: The bound local cluster service inherits nothing
    Then the bound local cluster service embeds nothing
