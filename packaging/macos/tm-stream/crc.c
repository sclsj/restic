// Hosted arm64 only. Check the framework's default embedded CRC32C.
#include <arm_acle.h>
#include <stdint.h>
#include <string.h>
#include <stddef.h>
uint32_t update32c(uint32_t crc, const uint8_t *p, size_t n) {
    while (n >= 8) {
        uint64_t word;
        memcpy(&word, p, sizeof word);
        crc = __crc32cd(crc, word);
        p += 8;
        n -= 8;
    }
    while (n--) crc = __crc32cb(crc, *p++);
    return crc;
}
