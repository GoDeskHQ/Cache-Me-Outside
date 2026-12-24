/*
 * Value digests for DIGEST: 64-bit XXH3 of a string value.
 *
 * XXH3 comes from the bundled xxHash single-header library (deps/xxhash,
 * BSD-2-Clause, see deps/xxhash/LICENSE). It is compiled inline here so its
 * symbols stay private and do not clash with the older xxhash in deps/lz4.
 */
#define XXH_INLINE_ALL
#define XXH_STATIC_LINKING_ONLY
#include "../deps/xxhash/xxhash.h"

#include "cmo_digest.h"

uint64_t cmoDigest64(const void *data, size_t len) {
    return (uint64_t)XXH3_64bits(data, len);
}

/* Write the digest as 16 lowercase hex digits plus a terminator into buf
 * (at least CMO_DIGEST_HEX_LEN + 1 bytes). Returns the number of digits. */
int cmoDigestHex(const void *data, size_t len, char *buf) {
    static const char hex[] = "0123456789abcdef";
    uint64_t h = cmoDigest64(data, len);
    for (int i = CMO_DIGEST_HEX_LEN - 1; i >= 0; i--) {
        buf[i] = hex[h & 0xf];
        h >>= 4;
    }
    buf[CMO_DIGEST_HEX_LEN] = '\0';
    return CMO_DIGEST_HEX_LEN;
}
