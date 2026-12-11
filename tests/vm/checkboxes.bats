#!/usr/bin/env bats
# checkboxes.py stable: a checkbox already in the plan keeps its id, since the
# VM checks covering it name it by that id.

setup() {
	CB=$BATS_TEST_DIRNAME/checkboxes.py
	BASE=$BATS_TEST_TMPDIR/base.md
	HEAD=$BATS_TEST_TMPDIR/head.md
	printf '%s\n' '## Phase 5 — services' '' '- [ ] mysql starts' '- [ ] redis wiring' \
		'      lands' '' '## Phase 6 — workers' '' '- [ ] a queue worker runs' >"$BASE"
}

@test "stable passes a checkbox added at the end of its phase" {
	printf '%s\n' '## Phase 5 — services' '' '- [ ] mysql starts' '- [ ] redis wiring' \
		'      lands' '- [ ] mailpit catches mail' '' '## Phase 6 — workers' '' '- [ ] a queue worker runs' >"$HEAD"
	run python3 "$CB" stable "$BASE" "$HEAD"
	[ "$status" -eq 0 ]
}

@test "stable names each checkbox one added in the middle of its phase pushed down" {
	printf '%s\n' '## Phase 5 — services' '' '- [ ] the binary log is off' '- [ ] mysql starts' '- [ ] redis wiring' \
		'      lands' '' '## Phase 6 — workers' '' '- [ ] a queue worker runs' >"$HEAD"
	run python3 "$CB" stable "$BASE" "$HEAD"
	[ "$status" -ne 0 ]
	[[ $output == *"5.1 is now 5.2: mysql starts"* ]]
	[[ $output == *"5.2 is now 5.3: redis wiring lands"* ]]
	[[ $output != *"6.1"* ]]
}

@test "stable names each checkbox one removed above it pulled up" {
	printf '%s\n' '## Phase 5 — services' '' '- [ ] redis wiring' '      lands' '' \
		'## Phase 6 — workers' '' '- [ ] a queue worker runs' >"$HEAD"
	run python3 "$CB" stable "$BASE" "$HEAD"
	[ "$status" -ne 0 ]
	[[ $output == *"5.2 is now 5.1: redis wiring lands"* ]]
}

@test "stable names a checkbox moved to the end of another phase" {
	printf '%s\n' '## Phase 5 — services' '' '- [ ] mysql starts' '' '## Phase 6 — workers' '' \
		'- [ ] a queue worker runs' '- [ ] redis wiring' '      lands' >"$HEAD"
	run python3 "$CB" stable "$BASE" "$HEAD"
	[ "$status" -ne 0 ]
	[[ $output == *"5.2 is now 6.2: redis wiring lands"* ]]
	[[ $output != *"5.1 is"* ]]
	[[ $output != *"6.1 is"* ]]
}

@test "stable keeps a checkbox in its own phase when an earlier phase words one the same" {
	printf '%s\n' '## Phase 4 — php' '' '- [ ] mysql starts' '' \
		'## Phase 5 — services' '' '- [ ] mysql starts' '- [ ] redis wiring' '      lands' '' \
		'## Phase 6 — workers' '' '- [ ] a queue worker runs' >"$HEAD"
	run python3 "$CB" stable "$BASE" "$HEAD"
	[ "$status" -eq 0 ]
}

@test "stable lets a checkbox's wording change where it stands" {
	printf '%s\n' '## Phase 5 — services' '' '- [ ] mysql starts with the binary log off' '- [ ] redis wiring' \
		'      lands' '' '## Phase 6 — workers' '' '- [ ] a queue worker runs' >"$HEAD"
	run python3 "$CB" stable "$BASE" "$HEAD"
	[ "$status" -eq 0 ]
}
