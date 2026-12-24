#ifndef CMO_DIGEST_H
#define CMO_DIGEST_H

#include <stddef.h>
#include <stdint.h>

#define CMO_DIGEST_HEX_LEN 16

uint64_t cmoDigest64(const void *data, size_t len);
int cmoDigestHex(const void *data, size_t len, char *buf);

#endif
