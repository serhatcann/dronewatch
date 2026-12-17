# kmod: the C kernel-module emulator. Runs inside kmod/Dockerfile; from the repo root use
# `make test-c` and `make lint`.
#
#   make          build/kmod_sim and build/kevent_dump
#   make test     the tests, with AddressSanitizer and UndefinedBehaviorSanitizer
#   make lint     GCC's static analyzer over every source file

CC      ?= cc
CFLAGS  := -std=c11 -D_GNU_SOURCE -O2 -g -Wall -Wextra -Werror -Iinclude -Isrc
SAN     := -fsanitize=address,undefined -fno-sanitize-recover=all -fno-omit-frame-pointer
HEADERS := include/kevent.h include/kproto.h src/kmod.h
BUILD   := build

.PHONY: all test lint clean

all: $(BUILD)/kmod_sim $(BUILD)/kevent_dump

$(BUILD):
	mkdir -p $@

$(BUILD)/kmod_sim: src/kmod_sim.c src/kmod.c $(HEADERS) | $(BUILD)
	$(CC) $(CFLAGS) -o $@ src/kmod_sim.c src/kmod.c

$(BUILD)/kevent_dump: src/kevent_dump.c src/kmod.c $(HEADERS) | $(BUILD)
	$(CC) $(CFLAGS) -o $@ src/kevent_dump.c src/kmod.c

$(BUILD)/test_kmod: tests/test_kmod.c src/kmod.c $(HEADERS) | $(BUILD)
	$(CC) $(CFLAGS) $(SAN) -o $@ tests/test_kmod.c src/kmod.c

test: $(BUILD)/test_kmod
	./$(BUILD)/test_kmod

lint:
	for f in src/*.c tests/*.c; do $(CC) $(CFLAGS) -fanalyzer -c -o /dev/null $$f || exit 1; done

clean:
	rm -rf $(BUILD)
