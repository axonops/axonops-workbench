# The methods of the service are what the web view can call. A new one must be
# added here on purpose, so that nothing that returns credentials, hosts or
# page state, or that takes a file path, appears unreviewed.
Feature: Bound surface of the cqlai service
  As a workbench maintainer
  I want the set of methods the web view can call to be fixed and reviewed
  So that a new method cannot silently expose credentials or run arbitrary code

  Scenario: The web view can call exactly these methods
    Then the cqlai service can be called from the web view only through these methods:
      | Ask            |
      | Cancel         |
      | Close          |
      | CloseAll       |
      | Connect        |
      | DDL            |
      | Execute        |
      | Keyspaces      |
      | Metadata       |
      | NextPage       |
      | Objects        |
      | QueryTrace     |
      | Reply          |
      | Status         |
      | Table          |
      | Tables         |
      | TestConnection |
      | Trace          |
      | UseKeyspace    |

  Scenario: Every method takes a context first and reports failures as an error
    Then every method of the cqlai service takes a context first and ends with an error

  Scenario: The bound service inherits nothing
    Then the bound cqlai service embeds nothing
