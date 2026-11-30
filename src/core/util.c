#include <math.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <time.h>
#include <unistd.h>

#include "internal.h"

void mem_set_err(mem_error *err, const char *fmt, ...) {
    if (err == NULL) {
        return;
    }
    va_list ap;
    va_start(ap, fmt);
    vsnprintf(err->message, sizeof err->message, fmt, ap);
    va_end(ap);
}

mem_status mem_fail(mem_error *err, mem_status st, const char *fmt, ...) {
    if (err != NULL) {
        va_list ap;
        va_start(ap, fmt);
        vsnprintf(err->message, sizeof err->message, fmt, ap);
        va_end(ap);
    }
    return st;
}

mem_status mem_sqlite_status(int rc) {
    switch (rc & 0xff) {
    case SQLITE_OK:
    case SQLITE_DONE:
    case SQLITE_ROW:
        return MEM_OK;
    case SQLITE_BUSY:
    case SQLITE_LOCKED:
        return MEM_ERR_UNAVAILABLE;
    case SQLITE_NOMEM:
    case SQLITE_FULL:
    case SQLITE_TOOBIG:
        return MEM_ERR_RESOURCE;
    case SQLITE_CORRUPT:
    case SQLITE_NOTADB:
    case SQLITE_FORMAT:
        return MEM_ERR_CORRUPT;
    case SQLITE_CONSTRAINT:
        return MEM_ERR_CONFLICT;
    case SQLITE_IOERR:
    case SQLITE_CANTOPEN:
    case SQLITE_READONLY:
    case SQLITE_PERM:
        return MEM_ERR_IO;
    default:
        return MEM_ERR_INTERNAL;
    }
}

const char *mem_status_name(mem_status status) {
    switch (status) {
    case MEM_OK: return "OK";
    case MEM_ERR_INVALID: return "INVALID";
    case MEM_ERR_CONFLICT: return "CONFLICT";
    case MEM_ERR_NOT_FOUND: return "NOT_FOUND";
    case MEM_ERR_RESOURCE: return "RESOURCE";
    case MEM_ERR_UNAVAILABLE: return "UNAVAILABLE";
    case MEM_ERR_IO: return "IO";
    case MEM_ERR_CORRUPT: return "CORRUPT";
    case MEM_ERR_INTERNAL: return "INTERNAL";
    }
    return "UNKNOWN";
}

uint32_t mem_abi_version(void) { return MEM_ABI_VERSION; }

uint64_t mem_now_ns(void) {
    struct timespec ts;
    clock_gettime(CLOCK_MONOTONIC, &ts);
    return (uint64_t)ts.tv_sec * 1000000000ull + (uint64_t)ts.tv_nsec;
}

bool mem_utf8_valid(const uint8_t *s, size_t len) {
    size_t i = 0;
    while (i < len) {
        uint8_t c = s[i];
        if (c < 0x80) {
            i++;
            continue;
        }
        size_t n;
        uint32_t cp;
        if (c >= 0xC2 && c <= 0xDF) {
            n = 1;
            cp = c & 0x1Fu;
        } else if (c >= 0xE0 && c <= 0xEF) {
            n = 2;
            cp = c & 0x0Fu;
        } else if (c >= 0xF0 && c <= 0xF4) {
            n = 3;
            cp = c & 0x07u;
        } else {
            return false;
        }
        if (len - i <= n) {
            return false;
        }
        for (size_t j = 1; j <= n; j++) {
            uint8_t cc = s[i + j];
            if ((cc & 0xC0) != 0x80) {
                return false;
            }
            cp = (cp << 6) | (cc & 0x3Fu);
        }
        if ((n == 2 && cp < 0x800) || (n == 3 && (cp < 0x10000 || cp > 0x10FFFF)) ||
            (cp >= 0xD800 && cp <= 0xDFFF)) {
            return false;
        }
        i += n + 1;
    }
    return true;
}

bool mem_utf8_boundary(const uint8_t *s, size_t len, size_t off) {
    if (off > len) {
        return false;
    }
    return off == len || (s[off] & 0xC0) != 0x80;
}

bool mem_id_valid(const char *s, size_t max) {
    if (s == NULL) {
        return false;
    }
    size_t n = strnlen(s, max + 1);
    return n >= 1 && n <= max && mem_utf8_valid((const uint8_t *)s, n);
}

size_t mem_page_size(void) {
    long p = sysconf(_SC_PAGESIZE);
    return p > 0 ? (size_t)p : 16384u;
}

size_t mem_round_page(size_t n) {
    size_t p = mem_page_size();
    size_t r = n % p;
    if (r == 0) {
        return n == 0 ? p : n;
    }
    size_t out;
    if (!mem_add_size(n, p - r, &out)) {
        return SIZE_MAX;
    }
    return out;
}

bool mem_normalize(const float *in, uint32_t dim, float *out) {
    if (in == NULL || dim == 0) {
        return false;
    }
    double sum = 0.0;
    for (uint32_t i = 0; i < dim; i++) {
        if (!isfinite(in[i])) {
            return false;
        }
        sum += (double)in[i] * (double)in[i];
    }
    double norm = sqrt(sum);
    if (!(norm > 1e-30) || !isfinite(norm)) {
        return false;
    }
    for (uint32_t i = 0; i < dim; i++) {
        out[i] = (float)((double)in[i] / norm);
    }
    return true;
}

void mem_store_le_f32(const float *in, size_t n, uint8_t *out) {
#if defined(__BYTE_ORDER__) && __BYTE_ORDER__ == __ORDER_LITTLE_ENDIAN__
    memcpy(out, in, n * sizeof(float));
#else
    for (size_t i = 0; i < n; i++) {
        uint32_t u;
        memcpy(&u, &in[i], 4);
        out[4 * i + 0] = (uint8_t)(u);
        out[4 * i + 1] = (uint8_t)(u >> 8);
        out[4 * i + 2] = (uint8_t)(u >> 16);
        out[4 * i + 3] = (uint8_t)(u >> 24);
    }
#endif
}

void mem_load_le_f32(const uint8_t *in, size_t n, float *out) {
#if defined(__BYTE_ORDER__) && __BYTE_ORDER__ == __ORDER_LITTLE_ENDIAN__
    memcpy(out, in, n * sizeof(float));
#else
    for (size_t i = 0; i < n; i++) {
        uint32_t u = (uint32_t)in[4 * i] | ((uint32_t)in[4 * i + 1] << 8) |
                     ((uint32_t)in[4 * i + 2] << 16) | ((uint32_t)in[4 * i + 3] << 24);
        memcpy(&out[i], &u, 4);
    }
#endif
}

/* ---- tracked allocator ---- */

static bool reserve(mem_allocator *a, size_t bytes) {
    if (bytes > a->budget || a->current > a->budget - bytes) {
        return false;
    }
    a->current += bytes;
    if (a->current > a->peak) {
        a->peak = a->current;
    }
    a->count++;
    return true;
}

void *mem_talloc_pages(mem_allocator *a, size_t bytes, size_t *alloc_bytes) {
    size_t sz = mem_round_page(bytes);
    if (sz == SIZE_MAX || !reserve(a, sz)) {
        return NULL;
    }
    void *p = NULL;
    if (posix_memalign(&p, mem_page_size(), sz) != 0) {
        a->current -= sz;
        return NULL;
    }
    memset(p, 0, sz);
    *alloc_bytes = sz;
    return p;
}

void *mem_talloc(mem_allocator *a, size_t bytes) {
    if (bytes == 0) {
        bytes = 1;
    }
    if (!reserve(a, bytes)) {
        return NULL;
    }
    void *p = calloc(1, bytes);
    if (p == NULL) {
        a->current -= bytes;
    }
    return p;
}

void mem_tfree(mem_allocator *a, void *p, size_t bytes) {
    if (p == NULL) {
        return;
    }
    if (bytes == 0) {
        bytes = 1;
    }
    a->current -= bytes;
    free(p);
}
