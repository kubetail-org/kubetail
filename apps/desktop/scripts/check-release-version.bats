#!/usr/bin/env bats

check() {
  run bash "$(dirname "$BATS_TEST_FILENAME")/check-release-version.sh" "$@"
}

@test "a final maps to its own RPM and MSI versions" {
  check desktop 1.2.3
  [ "$status" -eq 0 ]
  [ "$output" = $'rpm_version=1.2.3\nrpm_release=1\nmsi_version=1.2.3' ]
}

@test "an rc sorts before its final in the RPM and carries its number in the MSI" {
  check desktop 1.2.3-rc.4
  [ "$status" -eq 0 ]
  [ "$output" = $'rpm_version=1.2.3\nrpm_release=0.rc.4\nmsi_version=1.2.3.4' ]
}

@test "zero and multi-digit parts pass" {
  check desktop 0.1.0
  [ "$status" -eq 0 ]
  check desktop 10.20.30-rc.12
  [ "$status" -eq 0 ]
  [ "$output" = $'rpm_version=10.20.30\nrpm_release=0.rc.12\nmsi_version=10.20.30.12' ]
}

@test "a version outside the pattern fails" {
  for version in '' 1.2 v1.2.3 01.2.3 1.02.3 1.2.3-rc 1.2.3-rc.0 1.2.3-rc.01 \
    1.2.3-beta.1 1.2.3-rc.1.2 1.2.3+build 0.0.0-g0123456789ab '1.2.3 ' $'1.2.3\nmain'; do
    check desktop "$version"
    [ "$status" -eq 1 ]
    [[ "$output" == "Invalid release version \"$version\": want <x>.<y>.<z> or <x>.<y>.<z>-rc.<n>" ]]
  done
}

@test "a product other than desktop fails with the usage" {
  check cli 1.2.3
  [ "$status" -eq 2 ]
  [ "$output" = "usage: check-release-version.sh desktop <version>" ]
  check
  [ "$status" -eq 2 ]
}
