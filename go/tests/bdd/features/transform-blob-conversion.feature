# BLOB cells are edited as hex text. The web view picks a file with a dialog and
# asks for its content as hex; to preview a value it asks for the hex to be
# written to a temporary file of the right type, then opens that file.
#
# The web view never names a path: a file to read comes from a dialog grant,
# and a preview is written to the temp folder under a name made here. The
# Electron app took any path and any file extension. It also turned bad hex
# digits into zero bytes; here they are refused.
#
# Isolation: every scenario uses its own temporary folders, removed by the
# After hook (see the files features). Safe to run in parallel.
Feature: Converting blob content
  As a workbench user
  I want to load a file into a blob cell and preview a blob value
  So that I can work with binary data without the app touching other files

  Background:
    Given an empty workbench folder
    And a files service over the standard roots
    And a transform service

  Scenario: A picked file becomes 0x and lowercase hex
    Given the outside folder holds a file "pic.bin" containing "AB"
    And the user will pick the outside file "pic.bin"
    And I choose to open a file
    When I read the picked file as hex
    Then the operation succeeds
    And the hex is "0x4142"

  Scenario: An empty file is just the prefix
    Given the outside folder holds a file "empty.bin" containing ""
    And the user will pick the outside file "empty.bin"
    And I choose to open a file
    When I read the picked file as hex
    Then the hex is "0x"

  Scenario: A picked file can be read once
    Given the outside folder holds a file "pic.bin" containing "AB"
    And the user will pick the outside file "pic.bin"
    And I choose to open a file
    And I read the picked file as hex
    When I read the picked file as hex
    Then the operation fails with a transform grant error

  Scenario: A token that was never issued is refused
    When I read the grant "0000000000000000000000000000000000000000000000000000000000000000" as hex
    Then the operation fails with a transform grant error

  Scenario: A file over the blob limit is refused, not cut
    Given transform blobs are limited to 3 bytes
    And the outside folder holds a file "big.bin" containing "ABCD"
    And the user will pick the outside file "big.bin"
    And I choose to open a file
    When I read the picked file as hex
    Then the operation fails with a transform too large error

  Scenario: Hex becomes a preview file in the temp folder
    When I preview the hex "89504e47" as a "png" file
    Then the operation succeeds
    And the preview is a "png" file in the temp folder with a random name
    And the preview file holds the bytes "89504e47"

  Scenario: A 0x prefix and capital digits are accepted
    When I preview the hex "0x89504E47" as a "PNG" file
    Then the preview is a "png" file in the temp folder with a random name
    And the preview file holds the bytes "89504e47"

  Scenario: Two previews of the same value are two files
    When I preview the hex "00" as a "png" file
    And I preview the hex "00" as a "png" file
    Then the temp folder holds 2 files

  Scenario Outline: Hex that is not a whole number of bytes is refused and nothing is written
    When I preview the hex "<hex>" as a "png" file
    Then the operation fails with a transform invalid input error
    And the temp folder holds 0 files

    Examples:
      | hex     |
      |         |
      | 0x      |
      | abc     |
      | zz      |
      | 1g      |
      | ab cd   |
      | 0xabcd0 |
      | 0x0Xab  |

  Scenario Outline: A file type that is not a previewable media type is refused
    When I preview the hex "ab" as a "<type>" file
    Then the operation fails with a transform invalid input error
    And the temp folder holds 0 files

    Examples:
      | type      |
      |           |
      | exe       |
      | sh        |
      | png.exe   |
      | ../../x   |
      | pn g      |

  Scenario: A preview over the blob limit is refused and nothing is written
    Given transform blobs are limited to 4 bytes
    When I preview 5 bytes of hex as a "png" file
    Then the operation fails with a transform too large error
    And the temp folder holds 0 files

  Scenario: Previews past the file cap are refused and nothing more is written
    Given transform previews are limited to 2 files
    When I preview the hex "00" as a "png" file
    And I preview the hex "00" as a "png" file
    And I preview the hex "00" as a "png" file
    Then the operation fails with a transform too large error
    And the temp folder holds 2 files

  Scenario: Previews past the byte cap are refused and nothing more is written
    Given transform previews are limited to 3 bytes in total
    When I preview the hex "000000" as a "png" file
    And I preview the hex "00" as a "png" file
    Then the operation fails with a transform too large error
    And the temp folder holds 1 files
