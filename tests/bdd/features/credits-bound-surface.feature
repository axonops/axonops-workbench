# The credits service takes no SQL, no path and no parameter from the web view.
Feature: Bound surface of the credits service
  As a workbench maintainer
  I want the set of methods the web view can call to be fixed and reviewed
  So that a new method cannot silently let the web view run SQL or pick a file

  Scenario: The web view can call exactly these two methods
    Then the credits service can be called from the web view only through these methods:
      | Credits  |
      | Licenses |

  Scenario: The methods take no arguments from the web view
    Then no credits service method takes anything from the web view

  Scenario: The bound credits service inherits nothing
    Then the bound credits service embeds nothing
