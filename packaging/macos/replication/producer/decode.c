// Disposable fixture only. Use the SDK's algorithm constant and public decoder.
#include <stddef.h>
#include <compression.h>
size_t unpack_lzfse(uint8_t *dst, size_t cap, const uint8_t *src, size_t length) {
    return compression_decode_buffer(dst, cap, src, length, NULL, COMPRESSION_LZFSE);
}
