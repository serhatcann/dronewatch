/*
 * kevent_dump: writes three known kframes to stdout, exactly as kmod sends them. The Go decoder
 * checks these bytes field by field (go/internal/agent/kbridge/testdata/kevents.golden.bin), so
 * the C structs and the Go decoder can't drift apart. Regenerate with `make kmod-golden`.
 */
#include <stdint.h>
#include <stdio.h>
#include <string.h>

#include "kmod.h"

int main(void)
{
	struct kframe f[3];
	char longmsg[121];

	memset(f, 0, sizeof(f));

	/* Distinct bytes in every position, so a wrong offset or byte order shows. */
	f[0].device = 0;
	f[0].ev.timestamp_ns = 0x0123456789abcdefULL;
	f[0].ev.flow_id = 0xfedcba9876543210ULL;
	f[0].ev.seq = 1;
	f[0].ev.error_code = 0;
	f[0].ev.log_level = KLVL_DEBUG;
	kevent_msg(&f[0].ev, "imu: gyro drift %u mdeg/s", 12u);

	/* A typical event: drn-0042 is device 41; 2026-12-16T10:00:01.734Z. */
	f[1].device = 41;
	f[1].ev.timestamp_ns = 1797415201734000000ULL;
	f[1].ev.flow_id = 0xa1b2c3d4ULL;
	f[1].ev.seq = 99812;
	f[1].ev.error_code = -5;
	f[1].ev.log_level = KLVL_ERR;
	kevent_msg(&f[1].ev, "esc2: overcurrent trip, retry %d", 1);

	/* Extremes: the top bit of every integer set, and a message cut to 95 bytes. */
	memset(longmsg, 'x', sizeof(longmsg) - 1);
	longmsg[sizeof(longmsg) - 1] = '\0';
	f[2].device = UINT32_MAX - 1;
	f[2].ev.timestamp_ns = UINT64_MAX;
	f[2].ev.flow_id = 0x8000000000000001ULL;
	f[2].ev.seq = UINT32_MAX;
	f[2].ev.error_code = INT32_MIN;
	f[2].ev.log_level = KLVL_EMERG;
	kevent_msg(&f[2].ev, "%s", longmsg);

	if (fwrite(f, sizeof(f), 1, stdout) != 1) {
		perror("kevent_dump");
		return 1;
	}
	return 0;
}
