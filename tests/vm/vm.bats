#!/usr/bin/env bats
# vm.sh parts that run without a guest: the phase list and the timings report.
# vm.sh reads phases/ and logs/ next to itself, so each test gets a copy.

setup() {
	cp "$BATS_TEST_DIRNAME/vm.sh" "$BATS_TEST_TMPDIR/"
	mkdir -p "$BATS_TEST_TMPDIR/phases" "$BATS_TEST_TMPDIR/logs"
	touch "$BATS_TEST_TMPDIR/phases/05-services.sh" "$BATS_TEST_TMPDIR/phases/06-workers.sh"
	VM=$BATS_TEST_TMPDIR/vm.sh
}

@test "run refuses a list entry that is not a number" {
	run "$VM" run nobody@nowhere 05,x
	[ "$status" -ne 0 ]
	[[ $output == *"not a phase number: x"* ]]
}

@test "run refuses a list naming a phase that does not exist" {
	run "$VM" run nobody@nowhere 05,99
	[ "$status" -ne 0 ]
	[[ $output == *"no phase script for 99"* ]]
}

@test "timings gives each phase its total and the slowest checks first" {
	printf '%s\n' '100 START' '103 PASS 6.1 quick' '160 PASS 6.2 slow' '161 SUMMARY 06-workers: 2 pass' \
		>"$BATS_TEST_TMPDIR/logs/g_x-06-workers.log.times"
	run "$VM" timings g@x 6
	[ "$status" -eq 0 ]
	[[ ${lines[0]} == *"61s  06-workers" ]]
	[[ ${lines[1]} == *"57s PASS 6.2 slow" ]]
	[[ ${lines[2]} == *"3s PASS 6.1 quick" ]]
}

@test "timings says so when a guest has none" {
	run "$VM" timings g@x
	[ "$status" -ne 0 ]
	[[ $output == *"no timings for g@x"* ]]
}

@test "timings for a phase number covers every part, a letter only that part" {
	for p in 06a-workers 06b-service-sleep; do
		printf '%s\n' '100 START' '110 PASS 6.x one' >"$BATS_TEST_TMPDIR/logs/g_x-$p.log.times"
	done
	run "$VM" timings g@x 6
	[[ $output == *"06a-workers"* && $output == *"06b-service-sleep"* ]]
	run "$VM" timings g@x 6b
	[[ $output != *"06a-workers"* && $output == *"06b-service-sleep"* ]]
}

@test "run accepts a phase part but not other suffixes" {
	run "$VM" run nobody@nowhere 6bb
	[[ $output == *"not a phase number: 6bb"* ]]
	run "$VM" run nobody@nowhere 6z
	[[ $output == *"no phase script for 6z"* ]]
}
