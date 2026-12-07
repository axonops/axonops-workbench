# What the web view can call is part of the security boundary. The transform
# manager, its limits and its collaborators (the files service, the key store)
# stay in Go; the bound service takes no path, no key and no root name.
#
# Isolation: reads the type of the service only. No teardown needed.
Feature: Bound surface of the transform service
  As a workbench maintainer
  I want the set of methods the web view can call to be fixed and reviewed
  So that a new method cannot silently widen what a compromised web view can do

  Scenario: The web view can call exactly these 5 methods
    Then the web view can call exactly these transform methods:
      | DetectDifferences |
      | LoadMetadata      |
      | ReadBlobHex       |
      | SaveMetadata      |
      | WriteBlobPreview  |

  Scenario: Every method takes a context first and returns an error last
    Then every bound transform method takes a context first and returns an error last

  Scenario: The bound service inherits nothing
    Then the bound transform service embeds nothing
