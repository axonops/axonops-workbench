# What the web view can call is part of the security boundary. Go-only
# capabilities (adding roots from a path, learning a root's folder, sweeping
# temporary files) must stay off the bound service. The one way to make a root
# is AdoptFolder, which takes a single-use folder grant and a name and returns
# no path.
Feature: Bound surface of the files service
  As a workbench maintainer
  I want the set of methods the web view can call to be fixed and reviewed
  So that a new method cannot silently widen what a compromised web view can do

  Scenario: The web view can call exactly these 27 methods
    Then the web view can call exactly these methods:
      | AdoptFolder     |
      | AppendText      |
      | ChooseFolder    |
      | ChooseOpenFile  |
      | ChooseSaveFile  |
      | Copy            |
      | Exists          |
      | ExportFile      |
      | ExportTree      |
      | ImportFile      |
      | ImportTree      |
      | List            |
      | Mkdir           |
      | ReadBytes       |
      | ReadGrantBytes  |
      | ReadGrantText   |
      | ReadText        |
      | Remove          |
      | RemoveTree      |
      | Rename          |
      | Roots           |
      | Stat            |
      | StatGrant       |
      | WriteBytes      |
      | WriteGrantBytes |
      | WriteGrantText  |
      | WriteText       |

  Scenario: The bound service inherits nothing and returns no path fields
    Then the bound service embeds nothing and has no path fields
