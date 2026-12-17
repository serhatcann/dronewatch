/*
 * kevent.h: the kernel event ABI shared by the C emulator and the Go agent (PLAN.md §3.1).
 *
 * FROZEN. The Go decoder (go/internal/agent/kbridge) reads these bytes field by field, so
 * any change here is a contract change: update PLAN.md §3.1 first, then both sides.
 */
#ifndef DRONEWATCH_KEVENT_H
#define DRONEWATCH_KEVENT_H

#include <stdint.h>
#include <stddef.h>

/* printk-style levels; the agent maps them to DEBUG/INFO/WARN/ERROR/CRITICAL */
enum { KLVL_EMERG, KLVL_ALERT, KLVL_CRIT, KLVL_ERR, KLVL_WARNING, KLVL_NOTICE, KLVL_INFO, KLVL_DEBUG };

struct kevent {                 /* little-endian, 128 bytes, no implicit padding   */
    uint64_t timestamp_ns;      /*  0  CLOCK_REALTIME, ns                          */
    uint64_t flow_id;           /*  8  correlates the events of one operation      */
    uint32_t seq;               /* 16  per-device counter; gaps = kernel-side loss */
    int32_t  error_code;        /* 20  0 or -errno style                           */
    uint8_t  log_level;         /* 24  KLVL_*                                      */
    uint8_t  reserved[7];       /* 25                                              */
    char     message[96];       /* 32  NUL-terminated, truncated                   */
};
_Static_assert(sizeof(struct kevent) == 128, "kevent ABI");
_Static_assert(offsetof(struct kevent, message) == 32, "kevent ABI");

#endif /* DRONEWATCH_KEVENT_H */
