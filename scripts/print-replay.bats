#!/usr/bin/env bats

setup() {
  script="$BATS_TEST_DIRNAME/print-replay.sh"
  unset KIND_NODE_IMAGE ONLY_BUILD
}

@test "no command fails" {
  run bash "$script"
  [ "$status" -eq 2 ]
  [[ "$output" == *"usage:"* ]]
}

@test "with no variable set, it prints the command alone" {
  run bash "$script" "make test-e2e FULL=1" KIND_NODE_IMAGE ONLY_BUILD
  [ "$status" -eq 0 ]
  [ "$output" = "make test-e2e FULL=1" ]
}

@test "it prints each variable that is set, in order" {
  ONLY_BUILD=1 KIND_NODE_IMAGE=kindest/node:v1.34.0 run bash "$script" "make test-e2e FULL=1" KIND_NODE_IMAGE ONLY_BUILD
  [ "$output" = "make test-e2e FULL=1 KIND_NODE_IMAGE=kindest/node:v1.34.0 ONLY_BUILD=1" ]
}

@test "it skips an empty variable" {
  KIND_NODE_IMAGE= ONLY_BUILD=1 run bash "$script" "make test-e2e FULL=1" KIND_NODE_IMAGE ONLY_BUILD
  [ "$output" = "make test-e2e FULL=1 ONLY_BUILD=1" ]
}

@test "it quotes spaces and quote characters" {
  ONLY_BUILD='build only' KIND_NODE_IMAGE="x';id;'" run bash "$script" "make test-e2e FULL=1" KIND_NODE_IMAGE ONLY_BUILD
  [ "$output" = "make test-e2e FULL=1 KIND_NODE_IMAGE=x\\'\;id\;\\' ONLY_BUILD=build\\ only" ]
}
