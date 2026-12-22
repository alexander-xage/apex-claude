//go:build cef && !windows

#if defined(_MSC_VER)
#ifndef _CRT_SECURE_NO_WARNINGS
#define _CRT_SECURE_NO_WARNINGS
#endif
#endif

#include <ctype.h>
#include <errno.h>
#include <limits.h>
#include <stdarg.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>

#ifndef PATH_MAX
#define PATH_MAX 4096
#endif

#if defined(_WIN32)
#define WIN32_LEAN_AND_MEAN
#include <winsock2.h>
#include <ws2tcpip.h>
#include <windows.h>
#else
#include <arpa/inet.h>
#include <netinet/in.h>
#include <pthread.h>
#include <sys/socket.h>
#include <sys/time.h>
#include <time.h>
#endif

#include "include/cef_api_hash.h"
#include "include/capi/cef_app_capi.h"
#include "include/capi/cef_browser_capi.h"
#include "include/capi/cef_browser_process_handler_capi.h"
#include "include/capi/cef_client_capi.h"
#include "include/capi/cef_command_line_capi.h"
#include "include/capi/cef_devtools_message_observer_capi.h"
#include "include/capi/cef_display_handler_capi.h"
#include "include/capi/cef_drag_handler_capi.h"
#include "include/capi/cef_frame_capi.h"
#include "include/capi/cef_keyboard_handler_capi.h"
#include "include/capi/cef_life_span_handler_capi.h"
#include "include/capi/cef_permission_handler_capi.h"
#include "include/capi/cef_registration_capi.h"
#include "include/capi/cef_request_capi.h"
#include "include/capi/cef_request_context_capi.h"
#include "include/capi/cef_request_handler_capi.h"
#include "include/capi/cef_resource_request_handler_capi.h"
#include "include/capi/cef_task_capi.h"
#include "include/capi/views/cef_browser_view_capi.h"
#include "include/capi/views/cef_browser_view_delegate_capi.h"
#include "include/capi/views/cef_display_capi.h"
#include "include/capi/views/cef_fill_layout_capi.h"
#include "include/capi/views/cef_overlay_controller_capi.h"
#include "include/capi/views/cef_panel_capi.h"
#include "include/capi/views/cef_view_capi.h"
#include "include/capi/views/cef_window_capi.h"
#include "include/capi/views/cef_window_delegate_capi.h"

#include "bridge.h"

/* Compile-time ABI layout checks matching cef_runtime_windows.go on 64-bit Windows. */
#if defined(_WIN64)
typedef char cefhost_abi_check_display_size[(sizeof(cefhost_display_t) == 32) ? 1 : -1];
typedef char cefhost_abi_check_display_x[(offsetof(cefhost_display_t, x) == 8) ? 1 : -1];
typedef char cefhost_abi_check_display_prim[(offsetof(cefhost_display_t, is_primary) == 24) ? 1 : -1];
typedef char cefhost_abi_check_config_size[(sizeof(cefhost_config_t) == 120) ? 1 : -1];
typedef char cefhost_abi_check_config_mainx[(offsetof(cefhost_config_t, main_x) == 64) ? 1 : -1];
typedef char cefhost_abi_check_config_bg[(offsetof(cefhost_config_t, background_color) == 96) ? 1 : -1];
typedef char cefhost_abi_check_config_argv[(offsetof(cefhost_config_t, argv) == 112) ? 1 : -1];
#ifdef CEFHOST_BUILD_DLL
typedef char cefhost_abi_check_cb_size[(sizeof(cefhost_callbacks_t) == 64) ? 1 : -1];
#endif
#endif

#ifdef CEFHOST_BUILD_DLL
static cefhost_callbacks_t g_callbacks;

CEFHOST_API void cefhost_set_callbacks(const cefhost_callbacks_t* cb) {
    if (cb) {
        g_callbacks = *cb;
    } else {
        memset(&g_callbacks, 0, sizeof(g_callbacks));
    }
}

static void goCEFOnStarted(void) {
    if (g_callbacks.on_started) g_callbacks.on_started();
}
static void goCEFOnWindowClosing(char* window_id) {
    if (g_callbacks.on_window_closing) g_callbacks.on_window_closing(window_id);
}
static void goCEFOnWindowBoundsChanged(char* window_id, int x, int y, int w, int h, int64_t display_id) {
    if (g_callbacks.on_window_bounds_changed) {
        g_callbacks.on_window_bounds_changed(window_id, x, y, w, h, display_id);
    }
}
static void goCEFOnDevToolsMessage(char* tab_id, void* data, int len) {
    if (g_callbacks.on_devtools_message) g_callbacks.on_devtools_message(tab_id, data, len);
}
static void goCEFOnNavigation(char* tab_id, char* url, char* title) {
    if (g_callbacks.on_navigation) g_callbacks.on_navigation(tab_id, url, title);
}
static void goCEFOnTabClosed(char* tab_id) {
    if (g_callbacks.on_tab_closed) g_callbacks.on_tab_closed(tab_id);
}
static int goCEFOnBeforeResourceLoad(char* tab_id, char* url, char* method, int is_nav) {
    if (g_callbacks.on_before_resource_load) {
        return g_callbacks.on_before_resource_load(tab_id, url, method, is_nav);
    }
    return 0;
}
static void goCEFLog(char* msg) {
    if (g_callbacks.on_log) {
        g_callbacks.on_log(msg);
    } else if (msg) {
        fprintf(stderr, "apexcode: %s\n", msg);
    }
}
#endif

/* -------------------------------------------------------------------------
 * Portable atomics & synchronization primitives
 * ---------------------------------------------------------------------- */
#if defined(_MSC_VER)
typedef volatile long cefhost_atomic_t;
static inline int atomic_add(cefhost_atomic_t* p, int delta) {
    return (int)(InterlockedExchangeAdd(p, (LONG)delta) + delta);
}
static inline int atomic_sub(cefhost_atomic_t* p, int delta) {
    return (int)(InterlockedExchangeAdd(p, -(LONG)delta) - delta);
}
static inline int atomic_load(cefhost_atomic_t* p) {
    return (int)InterlockedCompareExchange(p, 0, 0);
}
static inline void atomic_store(cefhost_atomic_t* p, int v) {
    (void)InterlockedExchange(p, (LONG)v);
}
static inline int atomic_xchg(cefhost_atomic_t* p, int v) {
    return (int)InterlockedExchange(p, (LONG)v);
}
#else
typedef volatile int cefhost_atomic_t;
static inline int atomic_add(cefhost_atomic_t* p, int delta) {
    return __atomic_add_fetch(p, delta, __ATOMIC_ACQ_REL);
}
static inline int atomic_sub(cefhost_atomic_t* p, int delta) {
    return __atomic_sub_fetch(p, delta, __ATOMIC_ACQ_REL);
}
static inline int atomic_load(cefhost_atomic_t* p) {
    return __atomic_load_n(p, __ATOMIC_ACQUIRE);
}
static inline void atomic_store(cefhost_atomic_t* p, int v) {
    __atomic_store_n(p, v, __ATOMIC_RELEASE);
}
static inline int atomic_xchg(cefhost_atomic_t* p, int v) {
    return __atomic_exchange_n(p, v, __ATOMIC_ACQ_REL);
}
#endif

#if defined(_WIN32)
typedef CRITICAL_SECTION cefhost_mutex_t;
typedef CONDITION_VARIABLE cefhost_cond_t;
static void mtx_init(cefhost_mutex_t* m) { InitializeCriticalSection(m); }
static void mtx_destroy(cefhost_mutex_t* m) { DeleteCriticalSection(m); }
static void mtx_lock(cefhost_mutex_t* m) { EnterCriticalSection(m); }
static void mtx_unlock(cefhost_mutex_t* m) { LeaveCriticalSection(m); }
static void cnd_init(cefhost_cond_t* c) { InitializeConditionVariable(c); }
static void cnd_destroy(cefhost_cond_t* c) { (void)c; }
static void cnd_signal(cefhost_cond_t* c) { WakeAllConditionVariable(c); }
static int cnd_wait_ms(cefhost_cond_t* c, cefhost_mutex_t* m, DWORD ms) {
    return SleepConditionVariableCS(c, m, ms) ? 0 : -1;
}
#else
typedef pthread_mutex_t cefhost_mutex_t;
typedef pthread_cond_t cefhost_cond_t;
static void mtx_init(cefhost_mutex_t* m) { pthread_mutex_init(m, NULL); }
static void mtx_destroy(cefhost_mutex_t* m) { pthread_mutex_destroy(m); }
static void mtx_lock(cefhost_mutex_t* m) { pthread_mutex_lock(m); }
static void mtx_unlock(cefhost_mutex_t* m) { pthread_mutex_unlock(m); }
static void cnd_init(cefhost_cond_t* c) { pthread_cond_init(c, NULL); }
static void cnd_destroy(cefhost_cond_t* c) { pthread_cond_destroy(c); }
static void cnd_signal(cefhost_cond_t* c) { pthread_cond_broadcast(c); }
static int cnd_wait_ms(cefhost_cond_t* c, cefhost_mutex_t* m, int ms) {
    struct timeval tv;
    gettimeofday(&tv, NULL);
    struct timespec ts;
    ts.tv_sec = tv.tv_sec + ms / 1000;
    ts.tv_nsec = (tv.tv_usec * 1000L) + (long)(ms % 1000) * 1000000L;
    if (ts.tv_nsec >= 1000000000L) {
        ts.tv_sec += 1;
        ts.tv_nsec -= 1000000000L;
    }
    return pthread_cond_timedwait(c, m, &ts);
}
#endif

static void ceflog(const char* fmt, ...) {
    char buf[1024];
    va_list ap;
    va_start(ap, fmt);
    vsnprintf(buf, sizeof(buf), fmt, ap);
    va_end(ap);
    goCEFLog(buf);
}

/* -------------------------------------------------------------------------
 * Dynamically resolved CEF C API function pointers
 * ---------------------------------------------------------------------- */
static void* g_cef_lib = NULL;

static const char* (*p_cef_api_hash)(int, int) = NULL;
static int (*p_cef_execute_process)(const cef_main_args_t*, cef_app_t*, void*) = NULL;
static int (*p_cef_initialize)(const cef_main_args_t*, const cef_settings_t*, cef_app_t*, void*) = NULL;
static void (*p_cef_shutdown)(void) = NULL;
static void (*p_cef_run_message_loop)(void) = NULL;
static void (*p_cef_quit_message_loop)(void) = NULL;
static int (*p_cef_post_task)(cef_thread_id_t, cef_task_t*) = NULL;
static int (*p_cef_post_delayed_task)(cef_thread_id_t, cef_task_t*, int64_t) = NULL;
static int (*p_cef_currently_on)(cef_thread_id_t) = NULL;
static cef_window_t* (*p_cef_window_create_top_level)(cef_window_delegate_t*) = NULL;
static cef_panel_t* (*p_cef_panel_create)(cef_panel_delegate_t*) = NULL;
static cef_browser_view_t* (*p_cef_browser_view_create)(
    cef_client_t*, const cef_string_t*, const cef_browser_settings_t*,
    struct _cef_dictionary_value_t*, cef_request_context_t*, cef_browser_view_delegate_t*) = NULL;
static cef_request_context_t* (*p_cef_request_context_create_context)(
    const cef_request_context_settings_t*, struct _cef_request_context_handler_t*) = NULL;
static size_t (*p_cef_display_get_count)(void) = NULL;
static void (*p_cef_display_get_alls)(size_t*, cef_display_t**) = NULL;
static cef_display_t* (*p_cef_display_get_primary)(void) = NULL;
static int (*p_cef_string_utf8_to_utf16)(const char*, size_t, cef_string_utf16_t*) = NULL;
static int (*p_cef_string_utf16_to_utf8)(const cef_char_t*, size_t, cef_string_utf8_t*) = NULL;
static void (*p_cef_string_utf16_clear)(cef_string_utf16_t*) = NULL;
static void (*p_cef_string_utf8_clear)(cef_string_utf8_t*) = NULL;
static void (*p_cef_string_userfree_utf16_free)(cef_string_userfree_utf16_t) = NULL;

#define RESOLVE_SYM(name)                                                       \
    do {                                                                        \
        p_##name = cefhost_platform_get_sym(g_cef_lib, #name);                  \
        if (!p_##name) {                                                        \
            ceflog("cefhost: missing required symbol %s", #name);               \
            return -1;                                                          \
        }                                                                       \
    } while (0)

static int resolve_all_symbols(void) {
    RESOLVE_SYM(cef_api_hash);
    RESOLVE_SYM(cef_execute_process);
    RESOLVE_SYM(cef_initialize);
    RESOLVE_SYM(cef_shutdown);
    RESOLVE_SYM(cef_run_message_loop);
    RESOLVE_SYM(cef_quit_message_loop);
    RESOLVE_SYM(cef_post_task);
    RESOLVE_SYM(cef_post_delayed_task);
    RESOLVE_SYM(cef_currently_on);
    RESOLVE_SYM(cef_window_create_top_level);
    RESOLVE_SYM(cef_panel_create);
    RESOLVE_SYM(cef_browser_view_create);
    RESOLVE_SYM(cef_request_context_create_context);
    RESOLVE_SYM(cef_display_get_count);
    RESOLVE_SYM(cef_display_get_alls);
    RESOLVE_SYM(cef_display_get_primary);
    RESOLVE_SYM(cef_string_utf8_to_utf16);
    RESOLVE_SYM(cef_string_utf16_to_utf8);
    RESOLVE_SYM(cef_string_utf16_clear);
    RESOLVE_SYM(cef_string_utf8_clear);
    RESOLVE_SYM(cef_string_userfree_utf16_free);
    return 0;
}

/* -------------------------------------------------------------------------
 * Safe CEF string helpers (zero leaks)
 * ---------------------------------------------------------------------- */
static void str_from_utf8(const char* src, cef_string_t* dst) {
    memset(dst, 0, sizeof(*dst));
    if (src && *src) {
        p_cef_string_utf8_to_utf16(src, strlen(src), dst);
    }
}

static void str_clear(cef_string_t* s) {
    if (s) {
        p_cef_string_utf16_clear(s);
    }
}

static char* dup_str(const char* s) {
#if defined(_MSC_VER)
    return _strdup(s ? s : "");
#else
    return strdup(s ? s : "");
#endif
}

static char* str_to_cstr(const cef_string_t* s) {
    if (!s || !s->str || s->length == 0) {
        return dup_str("");
    }
    cef_string_utf8_t u8;
    memset(&u8, 0, sizeof(u8));
    if (!p_cef_string_utf16_to_utf8(s->str, s->length, &u8) || !u8.str) {
        p_cef_string_utf8_clear(&u8);
        return dup_str("");
    }
    char* out = (char*)malloc(u8.length + 1);
    if (out) {
        memcpy(out, u8.str, u8.length);
        out[u8.length] = '\0';
    }
    p_cef_string_utf8_clear(&u8);
    return out;
}

static char* userfree_to_cstr(cef_string_userfree_t ufs) {
    if (!ufs) {
        return dup_str("");
    }
    char* out = str_to_cstr((const cef_string_t*)ufs);
    p_cef_string_userfree_utf16_free(ufs);
    return out;
}

/* -------------------------------------------------------------------------
 * C-level shell RPC port guard (defense-in-depth before Go callback)
 * ---------------------------------------------------------------------- */
static int parse_ipv4_lenient_c(const char* host, unsigned int* out_octets) {
    if (!host || !*host) return 0;
    /* Strip trailing dot if present. */
    size_t len = strlen(host);
    char buf[256];
    if (len >= sizeof(buf)) return 0;
    memcpy(buf, host, len + 1);
    while (len > 0 && buf[len - 1] == '.') {
        buf[--len] = '\0';
    }
    if (len == 0) return 0;

    unsigned long long parts[4];
    int nparts = 0;
    char* p = buf;
    while (nparts < 4) {
        if (*p == '\0') return 0;
        char* end = NULL;
        errno = 0;
        int base = 10;
        if (p[0] == '0' && (p[1] == 'x' || p[1] == 'X')) {
            base = 16;
        } else if (p[0] == '0' && isdigit((unsigned char)p[1])) {
            base = 8;
        }
        if (!isdigit((unsigned char)*p)) return 0;
        unsigned long long v = strtoull(p, &end, base);
        if (errno != 0 || end == p) return 0;
        parts[nparts++] = v;
        if (*end == '\0') break;
        if (*end != '.') return 0;
        p = end + 1;
    }
    if (p[0] == '\0' || nparts == 0 || nparts > 4) return 0;
    for (int i = 0; i < nparts - 1; i++) {
        if (parts[i] > 255ULL) return 0;
    }
    unsigned long long addr = 0;
    if (nparts == 1) {
        if (parts[0] > 0xFFFFFFFFULL) return 0;
        addr = parts[0];
    } else if (nparts == 2) {
        if (parts[1] > 0xFFFFFFULL) return 0;
        addr = (parts[0] << 24) | parts[1];
    } else if (nparts == 3) {
        if (parts[2] > 0xFFFFULL) return 0;
        addr = (parts[0] << 24) | (parts[1] << 16) | parts[2];
    } else {
        if (parts[3] > 255ULL) return 0;
        addr = (parts[0] << 24) | (parts[1] << 16) | (parts[2] << 8) | parts[3];
    }
    out_octets[0] = (unsigned int)((addr >> 24) & 0xFF);
    out_octets[1] = (unsigned int)((addr >> 16) & 0xFF);
    out_octets[2] = (unsigned int)((addr >> 8) & 0xFF);
    out_octets[3] = (unsigned int)(addr & 0xFF);
    return 1;
}

static int str_eq_ci(const char* a, const char* b) {
    while (*a && *b) {
        if (tolower((unsigned char)*a) != tolower((unsigned char)*b)) return 0;
        a++;
        b++;
    }
    return *a == *b;
}

CEFHOST_API int cefhost_is_blocked_shell_url(const char* url, int shell_rpc_port) {
    if (!url || !*url || shell_rpc_port <= 0) return 0;

    const char* scheme_end = strstr(url, "://");
    if (!scheme_end) return 0;
    size_t scheme_len = (size_t)(scheme_end - url);
    char scheme[16];
    if (scheme_len >= sizeof(scheme)) return 0;
    for (size_t i = 0; i < scheme_len; i++) {
        scheme[i] = (char)tolower((unsigned char)url[i]);
    }
    scheme[scheme_len] = '\0';

    int is_http_like = (strcmp(scheme, "http") == 0 || strcmp(scheme, "https") == 0 ||
                        strcmp(scheme, "ws") == 0 || strcmp(scheme, "wss") == 0);
    if (!is_http_like) return 0;

    const char* auth_start = scheme_end + 3;
    const char* auth_end = auth_start;
    while (*auth_end && *auth_end != '/' && *auth_end != '?' && *auth_end != '#') {
        auth_end++;
    }
    /* Strip optional userinfo@ */
    const char* at = auth_start;
    while (at < auth_end) {
        if (*at == '@') auth_start = at + 1;
        at++;
    }

    char host[256];
    int port = -1;
    if (auth_start < auth_end && *auth_start == '[') {
        const char* close_b = memchr(auth_start, ']', (size_t)(auth_end - auth_start));
        if (!close_b) return 1; /* malformed authority: fail closed */
        size_t hlen = (size_t)(close_b - (auth_start + 1));
        if (hlen >= sizeof(host)) return 1;
        memcpy(host, auth_start + 1, hlen);
        host[hlen] = '\0';
        if (close_b + 1 < auth_end && *(close_b + 1) == ':') {
            port = atoi(close_b + 2);
        }
    } else {
        const char* p = auth_end;
        const char* last_colon = NULL;
        while (p > auth_start) {
            p--;
            if (*p == ':') {
                last_colon = p;
                break;
            }
        }
        size_t hlen = last_colon ? (size_t)(last_colon - auth_start) : (size_t)(auth_end - auth_start);
        if (hlen >= sizeof(host)) return 1;
        memcpy(host, auth_start, hlen);
        host[hlen] = '\0';
        if (last_colon && last_colon + 1 < auth_end) {
            port = atoi(last_colon + 1);
        }
    }
    if (port < 0) {
        port = (strcmp(scheme, "https") == 0 || strcmp(scheme, "wss") == 0) ? 443 : 80;
    }
    if (port != shell_rpc_port) {
        return 0;
    }

    /* Strip trailing dots from host for localhost checks. */
    size_t hlen = strlen(host);
    while (hlen > 0 && host[hlen - 1] == '.') {
        host[--hlen] = '\0';
    }
    if (str_eq_ci(host, "localhost")) {
        return 1;
    }
    /* Match *.localhost */
    if (hlen > 10 && str_eq_ci(host + hlen - 10, ".localhost")) {
        return 1;
    }
    /* Fail closed on any IPv6 zone ID (e.g. ::1%25lo0 or ::1%lo0) targeting the RPC port. */
    if (strchr(host, '%') != NULL) {
        return 1;
    }
    /* Parse full IPv6 addresses via inet_pton (catches ::0:1, 0000::1, ::FfFf:127.0.0.1, ::127.0.0.1, etc.). */
    struct in6_addr addr6;
    if (inet_pton(AF_INET6, host, &addr6) == 1) {
        const unsigned char* b = (const unsigned char*)&addr6;
        if (IN6_IS_ADDR_LOOPBACK(&addr6) || IN6_IS_ADDR_UNSPECIFIED(&addr6)) {
            return 1;
        }
        /* IPv4-mapped IPv6 (::ffff:a.b.c.d) — fail closed on loopback/unspecified (and any mapped addr hitting rpc port). */
        int is_v4_mapped = 1;
        for (int i = 0; i < 10; i++) {
            if (b[i] != 0) { is_v4_mapped = 0; break; }
        }
        if (is_v4_mapped && b[10] == 0xff && b[11] == 0xff) {
            return 1;
        }
        /* IPv4-compatible IPv6 (::a.b.c.d) — check 127.0.0.0/8 and 0.0.0.0. */
        int is_v4_compat = 1;
        for (int i = 0; i < 12; i++) {
            if (b[i] != 0) { is_v4_compat = 0; break; }
        }
        if (is_v4_compat && (b[12] == 127 || (b[12] == 0 && b[13] == 0 && b[14] == 0 && b[15] == 0))) {
            return 1;
        }
        return 0;
    }

    unsigned int oct[4];
    if (parse_ipv4_lenient_c(host, oct)) {
        if (oct[0] == 127 || (oct[0] == 0 && oct[1] == 0 && oct[2] == 0 && oct[3] == 0)) {
            return 1;
        }
    }
    return 0;
}

/* -------------------------------------------------------------------------
 * Atomic reference counting helpers
 * ---------------------------------------------------------------------- */
typedef struct ref_obj {
    cefhost_atomic_t count;
    void (*destroy)(void* owner);
    void* owner;
} ref_obj_t;

#define DEFINE_REFCOUNT_METHODS(PREFIX, STRUCT_TYPE, REF_FIELD)                       \
    static void CEF_CALLBACK PREFIX##_add_ref(cef_base_ref_counted_t* self) {         \
        STRUCT_TYPE* obj = (STRUCT_TYPE*)self;                                        \
        atomic_add(&obj->REF_FIELD, 1);                                               \
    }                                                                                 \
    static int CEF_CALLBACK PREFIX##_has_one_ref(cef_base_ref_counted_t* self) {      \
        STRUCT_TYPE* obj = (STRUCT_TYPE*)self;                                        \
        return atomic_load(&obj->REF_FIELD) == 1;                                     \
    }                                                                                 \
    static int CEF_CALLBACK PREFIX##_has_at_least_one_ref(cef_base_ref_counted_t* self) { \
        STRUCT_TYPE* obj = (STRUCT_TYPE*)self;                                        \
        return atomic_load(&obj->REF_FIELD) > 0;                                      \
    }

#define INIT_BASE_REF(PTR, CEF_STRUCT_TYPE, PREFIX, REF_FIELD)                        \
    do {                                                                              \
        cef_base_ref_counted_t* _b = (cef_base_ref_counted_t*)(PTR);                  \
        _b->size = sizeof(CEF_STRUCT_TYPE);                                           \
        _b->add_ref = PREFIX##_add_ref;                                               \
        _b->release = PREFIX##_release;                                               \
        _b->has_one_ref = PREFIX##_has_one_ref;                                       \
        _b->has_at_least_one_ref = PREFIX##_has_at_least_one_ref;                     \
        (PTR)->REF_FIELD = 1;                                                         \
    } while (0)

#define INIT_SUB_BASE_REF(PTR, CEF_STRUCT_TYPE, PREFIX, REF_FIELD)                    \
    INIT_BASE_REF(PTR, CEF_STRUCT_TYPE, PREFIX, REF_FIELD)

/* -------------------------------------------------------------------------
 * Global state
 * ---------------------------------------------------------------------- */
static cefhost_mutex_t g_mu;
static int g_mu_inited = 0;
static cefhost_atomic_t g_initialized = 0;
static cefhost_atomic_t g_shutting_down = 0;
static cefhost_atomic_t g_open_browsers = 0;
static double g_zoom_level = 0.0;
static cefhost_config_t g_cfg;
static char* g_root_cache_path = NULL;
static char* g_main_url = NULL;
static char* g_main_title = NULL;
static char* g_app_name = NULL;

typedef struct window_entry {
    char* id;
    cef_window_t* window;
    cef_browser_t* browser;
    struct window_entry* next;
} window_entry_t;

typedef struct pending_cdp_msg {
    void* data;
    size_t len;
    struct pending_cdp_msg* next;
} pending_cdp_msg_t;

typedef struct tab_entry {
    char* tab_id;
    char* window_id;
    char* last_url;
    char* last_title;
    cef_browser_t* browser;
    cef_overlay_controller_t* overlay;
    cef_registration_t* devtools_reg;
    pending_cdp_msg_t* pending_head;
    pending_cdp_msg_t* pending_tail;
    int closed;
    struct tab_entry* next;
} tab_entry_t;

typedef struct ctx_cache_entry {
    char* cache_path;
    cef_request_context_t* ctx;
    struct ctx_cache_entry* next;
} ctx_cache_entry_t;

static window_entry_t* g_windows = NULL;
static tab_entry_t* g_tabs = NULL;
static ctx_cache_entry_t* g_ctx_cache = NULL;

static cef_window_t* retain_window(const char* id);
static int is_background_mode(void);

static void ui_destroy_overlay_task(void* raw) {
    cef_overlay_controller_t* ov = (cef_overlay_controller_t*)raw;
    if (!ov) return;
    if (ov->is_valid(ov)) {
        ov->destroy(ov);
    }
    ov->base.release((cef_base_ref_counted_t*)ov);
}

static void ensure_mu(void) {
    if (!g_mu_inited) {
        mtx_init(&g_mu);
        g_mu_inited = 1;
    }
}

static window_entry_t* find_window_locked(const char* id) {
    if (!id || !*id) id = "main";
    for (window_entry_t* w = g_windows; w; w = w->next) {
        if (strcmp(w->id, id) == 0) return w;
    }
    return NULL;
}

static tab_entry_t* find_tab_locked(const char* tab_id) {
    if (!tab_id || !*tab_id) return NULL;
    for (tab_entry_t* t = g_tabs; t; t = t->next) {
        if (strcmp(t->tab_id, tab_id) == 0) return t;
    }
    return NULL;
}

static void free_pending_cdp(tab_entry_t* t) {
    pending_cdp_msg_t* m = t->pending_head;
    while (m) {
        pending_cdp_msg_t* next = m->next;
        free(m->data);
        free(m);
        m = next;
    }
    t->pending_head = t->pending_tail = NULL;
}

/* -------------------------------------------------------------------------
 * Generic UI-thread task wrapper
 * ---------------------------------------------------------------------- */
typedef void (*task_fn_t)(void* arg);

typedef struct apex_task {
    cef_task_t base;
    cefhost_atomic_t ref_count;
    task_fn_t fn;
    void* arg;
} apex_task_t;

DEFINE_REFCOUNT_METHODS(apex_task, apex_task_t, ref_count)
static int CEF_CALLBACK apex_task_release(cef_base_ref_counted_t* self) {
    apex_task_t* t = (apex_task_t*)self;
    int r = atomic_sub(&t->ref_count, 1);
    if (r == 0) {
        free(t);
        return 1;
    }
    return 0;
}

static void CEF_CALLBACK apex_task_execute(cef_task_t* self) {
    apex_task_t* t = (apex_task_t*)self;
    if (t->fn) {
        t->fn(t->arg);
    }
}

static int post_ui_task(task_fn_t fn, void* arg) {
    if (!p_cef_currently_on || !p_cef_post_task) return -1;
    if (p_cef_currently_on(TID_UI)) {
        fn(arg);
        return 0;
    }
    if (atomic_load(&g_shutting_down)) {
        return -1;
    }
    apex_task_t* t = (apex_task_t*)calloc(1, sizeof(apex_task_t));
    if (!t) return -1;
    INIT_BASE_REF(t, cef_task_t, apex_task, ref_count);
    t->base.execute = apex_task_execute;
    t->fn = fn;
    t->arg = arg;
    int ok = p_cef_post_task(TID_UI, &t->base);
    /* CEF takes ownership of our initial ref (CppToC_Wrap semantics). */
    return ok ? 0 : -1;
}

static int post_ui_delayed_task(task_fn_t fn, void* arg, int64_t delay_ms) {
    if (!p_cef_post_delayed_task) return -1;
    apex_task_t* t = (apex_task_t*)calloc(1, sizeof(apex_task_t));
    if (!t) return -1;
    INIT_BASE_REF(t, cef_task_t, apex_task, ref_count);
    t->base.execute = apex_task_execute;
    t->fn = fn;
    t->arg = arg;
    int ok = p_cef_post_delayed_task(TID_UI, &t->base, delay_ms);
    /* CEF takes ownership of our initial ref. */
    return ok ? 0 : -1;
}

/* Release a refcounted CEF object pointer (incoming refptr_diff callback params arrive with +1 ref). */
static inline void cef_release(void* p) {
    if (p) {
        cef_base_ref_counted_t* b = (cef_base_ref_counted_t*)p;
        if (b->release) {
            b->release(b);
        }
    }
}

/* -------------------------------------------------------------------------
 * ResourceRequestHandler (IO thread — embedded tabs ONLY)
 * ---------------------------------------------------------------------- */
typedef struct apex_res_handler {
    cef_resource_request_handler_t base;
    cefhost_atomic_t ref_count;
    char* tab_id;
    int is_top_nav;
} apex_res_handler_t;

DEFINE_REFCOUNT_METHODS(apex_res, apex_res_handler_t, ref_count)
static int CEF_CALLBACK apex_res_release(cef_base_ref_counted_t* self) {
    apex_res_handler_t* h = (apex_res_handler_t*)self;
    int r = atomic_sub(&h->ref_count, 1);
    if (r == 0) {
        free(h->tab_id);
        free(h);
        return 1;
    }
    return 0;
}

static cef_return_value_t CEF_CALLBACK apex_res_on_before_resource_load(
    cef_resource_request_handler_t* self,
    cef_browser_t* browser,
    cef_frame_t* frame,
    cef_request_t* request,
    struct _cef_callback_t* callback) {
    apex_res_handler_t* h = (apex_res_handler_t*)self;
    int blocked = 0;
    if (request) {
        char* url = userfree_to_cstr(request->get_url(request));
        char* method = userfree_to_cstr(request->get_method(request));
        /* 1. Fast C-level defense-in-depth check against shell RPC loopback port. */
        if (cefhost_is_blocked_shell_url(url, g_cfg.shell_rpc_port)) {
            blocked = 1;
        }
        /* 2. Full Go-level SSRF, BlockPatterns, and exfiltration guard. */
        if (!blocked) {
            blocked = goCEFOnBeforeResourceLoad(h->tab_id, url, method, h->is_top_nav);
        }
        free(url);
        free(method);
    }
    cef_release(browser);
    cef_release(frame);
    cef_release(request);
    cef_release(callback);
    return blocked ? RV_CANCEL : RV_CONTINUE;
}

static apex_res_handler_t* new_res_handler(const char* tab_id, int is_top_nav) {
    apex_res_handler_t* h = (apex_res_handler_t*)calloc(1, sizeof(apex_res_handler_t));
    if (!h) return NULL;
    INIT_BASE_REF(h, cef_resource_request_handler_t, apex_res, ref_count);
    h->tab_id = dup_str(tab_id);
    h->is_top_nav = is_top_nav;
    h->base.on_before_resource_load = apex_res_on_before_resource_load;
    return h;
}

/* -------------------------------------------------------------------------
 * RequestHandler (shared base for shell & embedded clients)
 * ---------------------------------------------------------------------- */
typedef struct apex_req_handler {
    cef_request_handler_t base;
    cefhost_atomic_t ref_count;
    int is_embedded;
    char* owner_id;
} apex_req_handler_t;

DEFINE_REFCOUNT_METHODS(apex_req, apex_req_handler_t, ref_count)
static int CEF_CALLBACK apex_req_release(cef_base_ref_counted_t* self) {
    apex_req_handler_t* h = (apex_req_handler_t*)self;
    int r = atomic_sub(&h->ref_count, 1);
    if (r == 0) {
        free(h->owner_id);
        free(h);
        return 1;
    }
    return 0;
}

static int CEF_CALLBACK apex_req_on_before_browse(
    cef_request_handler_t* self,
    cef_browser_t* browser,
    cef_frame_t* frame,
    cef_request_t* request,
    int user_gesture,
    int is_redirect) {
    (void)user_gesture;
    (void)is_redirect;
    apex_req_handler_t* h = (apex_req_handler_t*)self;
    int blocked = 0;
    if (h->is_embedded && request) {
        char* url = userfree_to_cstr(request->get_url(request));
        char* method = userfree_to_cstr(request->get_method(request));
        int is_nav = (frame && frame->is_main && frame->is_main(frame)) ? 1 : 0;
        blocked = cefhost_is_blocked_shell_url(url, g_cfg.shell_rpc_port);
        if (!blocked) {
            blocked = goCEFOnBeforeResourceLoad(h->owner_id, url, method, is_nav);
        }
        free(url);
        free(method);
    }
    cef_release(browser);
    cef_release(frame);
    cef_release(request);
    return blocked ? 1 : 0;
}

static cef_resource_request_handler_t* CEF_CALLBACK apex_req_get_resource_request_handler(
    cef_request_handler_t* self,
    cef_browser_t* browser,
    cef_frame_t* frame,
    cef_request_t* request,
    int is_navigation,
    int is_download,
    const cef_string_t* request_initiator,
    int* disable_default_handling) {
    (void)is_download;
    (void)request_initiator;
    (void)disable_default_handling;
    apex_req_handler_t* h = (apex_req_handler_t*)self;
    cef_resource_request_handler_t* out = NULL;
    if (h->is_embedded) {
        int is_top_nav = (is_navigation && frame && frame->is_main && frame->is_main(frame)) ? 1 : 0;
        apex_res_handler_t* rh = new_res_handler(h->owner_id, is_top_nav);
        out = rh ? &rh->base : NULL;
    }
    cef_release(browser);
    cef_release(frame);
    cef_release(request);
    return out;
}

static apex_req_handler_t* new_req_handler(int is_embedded, const char* owner_id) {
    apex_req_handler_t* h = (apex_req_handler_t*)calloc(1, sizeof(apex_req_handler_t));
    if (!h) return NULL;
    INIT_BASE_REF(h, cef_request_handler_t, apex_req, ref_count);
    h->is_embedded = is_embedded;
    h->owner_id = dup_str(owner_id);
    h->base.on_before_browse = apex_req_on_before_browse;
    h->base.get_resource_request_handler = apex_req_get_resource_request_handler;
    return h;
}

/* -------------------------------------------------------------------------
 * DevToolsMessageObserver (embedded tabs — in-process CDP, ZERO TCP ports!)
 * ---------------------------------------------------------------------- */
typedef struct apex_dt_observer {
    cef_dev_tools_message_observer_t base;
    cefhost_atomic_t ref_count;
    char* tab_id;
} apex_dt_observer_t;

DEFINE_REFCOUNT_METHODS(apex_dt, apex_dt_observer_t, ref_count)
static int CEF_CALLBACK apex_dt_release(cef_base_ref_counted_t* self) {
    apex_dt_observer_t* o = (apex_dt_observer_t*)self;
    int r = atomic_sub(&o->ref_count, 1);
    if (r == 0) {
        free(o->tab_id);
        free(o);
        return 1;
    }
    return 0;
}

static int CEF_CALLBACK apex_dt_on_message(
    cef_dev_tools_message_observer_t* self,
    cef_browser_t* browser,
    const void* message,
    size_t message_size) {
    apex_dt_observer_t* o = (apex_dt_observer_t*)self;
    if (message && message_size > 0) {
        goCEFOnDevToolsMessage(o->tab_id, (void*)message, (int)message_size);
    }
    cef_release(browser);
    return 1; /* handled: skip CEF double-parsing */
}

static apex_dt_observer_t* new_dt_observer(const char* tab_id) {
    apex_dt_observer_t* o = (apex_dt_observer_t*)calloc(1, sizeof(apex_dt_observer_t));
    if (!o) return NULL;
    INIT_BASE_REF(o, cef_dev_tools_message_observer_t, apex_dt, ref_count);
    o->tab_id = dup_str(tab_id);
    o->base.on_dev_tools_message = apex_dt_on_message;
    return o;
}

/* -------------------------------------------------------------------------
 * DisplayHandler (embedded tabs — live URL/title sync)
 * ---------------------------------------------------------------------- */
typedef struct apex_display_handler {
    cef_display_handler_t base;
    cefhost_atomic_t ref_count;
    char* tab_id;
} apex_display_handler_t;

DEFINE_REFCOUNT_METHODS(apex_disp, apex_display_handler_t, ref_count)
static int CEF_CALLBACK apex_disp_release(cef_base_ref_counted_t* self) {
    apex_display_handler_t* d = (apex_display_handler_t*)self;
    int r = atomic_sub(&d->ref_count, 1);
    if (r == 0) {
        free(d->tab_id);
        free(d);
        return 1;
    }
    return 0;
}

static void CEF_CALLBACK apex_disp_on_address_change(
    cef_display_handler_t* self,
    cef_browser_t* browser,
    cef_frame_t* frame,
    const cef_string_t* url) {
    if (frame && frame->is_main && frame->is_main(frame)) {
        apex_display_handler_t* d = (apex_display_handler_t*)self;
        char* u = str_to_cstr(url);
        char* title_copy = NULL;
        mtx_lock(&g_mu);
        tab_entry_t* t = find_tab_locked(d->tab_id);
        if (t) {
            free(t->last_url);
            t->last_url = dup_str(u);
            title_copy = dup_str(t->last_title);
        }
        mtx_unlock(&g_mu);
        goCEFOnNavigation(d->tab_id, u, title_copy ? title_copy : "");
        free(u);
        free(title_copy);
    }
    cef_release(browser);
    cef_release(frame);
}

static void CEF_CALLBACK apex_disp_on_title_change(
    cef_display_handler_t* self,
    cef_browser_t* browser,
    const cef_string_t* title) {
    apex_display_handler_t* d = (apex_display_handler_t*)self;
    char* ti = str_to_cstr(title);
    char* url_copy = NULL;
    mtx_lock(&g_mu);
    tab_entry_t* t = find_tab_locked(d->tab_id);
    if (t) {
        free(t->last_title);
        t->last_title = dup_str(ti);
        url_copy = dup_str(t->last_url);
    }
    mtx_unlock(&g_mu);
    goCEFOnNavigation(d->tab_id, url_copy ? url_copy : "", ti);
    free(ti);
    free(url_copy);
    cef_release(browser);
}

static apex_display_handler_t* new_display_handler(const char* tab_id) {
    apex_display_handler_t* d = (apex_display_handler_t*)calloc(1, sizeof(apex_display_handler_t));
    if (!d) return NULL;
    INIT_BASE_REF(d, cef_display_handler_t, apex_disp, ref_count);
    d->tab_id = dup_str(tab_id);
    d->base.on_address_change = apex_disp_on_address_change;
    d->base.on_title_change = apex_disp_on_title_change;
    return d;
}

/* -------------------------------------------------------------------------
 * LifeSpanHandler
 * ---------------------------------------------------------------------- */
typedef struct apex_lifespan_handler {
    cef_life_span_handler_t base;
    cefhost_atomic_t ref_count;
    int is_embedded;
    char* owner_id;
} apex_lifespan_handler_t;

DEFINE_REFCOUNT_METHODS(apex_ls, apex_lifespan_handler_t, ref_count)
static int CEF_CALLBACK apex_ls_release(cef_base_ref_counted_t* self) {
    apex_lifespan_handler_t* h = (apex_lifespan_handler_t*)self;
    int r = atomic_sub(&h->ref_count, 1);
    if (r == 0) {
        free(h->owner_id);
        free(h);
        return 1;
    }
    return 0;
}

static int CEF_CALLBACK apex_ls_on_before_popup(
    cef_life_span_handler_t* self,
    cef_browser_t* browser,
    cef_frame_t* frame,
    int popup_id,
    const cef_string_t* target_url,
    const cef_string_t* target_frame_name,
    cef_window_open_disposition_t target_disposition,
    int user_gesture,
    const cef_popup_features_t* popupFeatures,
    struct _cef_window_info_t* windowInfo,
    struct _cef_client_t** client,
    struct _cef_browser_settings_t* settings,
    struct _cef_dictionary_value_t** extra_info,
    int* no_javascript_access) {
    (void)self;
    (void)browser;
    (void)frame;
    (void)popup_id;
    (void)target_url;
    (void)target_frame_name;
    (void)target_disposition;
    (void)user_gesture;
    (void)popupFeatures;
    (void)windowInfo;
    (void)client;
    (void)settings;
    (void)extra_info;
    (void)no_javascript_access;
    /* Always block unguarded rogue popups in both shell windows and embedded tabs. */
    cef_release(browser);
    cef_release(frame);
    return 1;
}

static void CEF_CALLBACK apex_ls_on_after_created(
    cef_life_span_handler_t* self,
    cef_browser_t* browser) {
    apex_lifespan_handler_t* h = (apex_lifespan_handler_t*)self;
    if (!browser) return;
    atomic_add(&g_open_browsers, 1);

    if (!h->is_embedded) {
        browser->base.add_ref((cef_base_ref_counted_t*)browser);
        double z = 0.0;
        mtx_lock(&g_mu);
        window_entry_t* w = find_window_locked(h->owner_id);
        if (w) {
            if (w->browser) {
                w->browser->base.release((cef_base_ref_counted_t*)w->browser);
            }
            w->browser = browser;
        } else {
            browser->base.release((cef_base_ref_counted_t*)browser);
        }
        z = g_zoom_level;
        mtx_unlock(&g_mu);

        if (z != 0.0) {
            cef_browser_host_t* host = browser->get_host(browser);
            if (host) {
                host->set_zoom_level(host, z);
                host->base.release((cef_base_ref_counted_t*)host);
            }
        }
        cef_release(browser); /* release incoming CppToC_Wrap ref */
        return;
    }

    /* Embedded tab: retain browser ref, register DevTools observer, flush queued CDP messages. */
    browser->base.add_ref((cef_base_ref_counted_t*)browser);
    cef_browser_host_t* host = browser->get_host(browser);
    cef_registration_t* reg = NULL;
    if (host) {
        apex_dt_observer_t* obs = new_dt_observer(h->owner_id);
        if (obs) {
            /* CEF takes ownership of obs's initial ref. */
            reg = host->add_dev_tools_message_observer(host, &obs->base);
        }
    }

    pending_cdp_msg_t* flush_head = NULL;
    mtx_lock(&g_mu);
    tab_entry_t* t = find_tab_locked(h->owner_id);
    if (t && !t->closed) {
        if (t->browser) {
            t->browser->base.release((cef_base_ref_counted_t*)t->browser);
        }
        t->browser = browser;
        if (t->devtools_reg) {
            t->devtools_reg->base.release((cef_base_ref_counted_t*)t->devtools_reg);
        }
        t->devtools_reg = reg;
        flush_head = t->pending_head;
        t->pending_head = t->pending_tail = NULL;
    } else {
        if (reg) reg->base.release((cef_base_ref_counted_t*)reg);
        browser->base.release((cef_base_ref_counted_t*)browser);
    }
    mtx_unlock(&g_mu);

    if (host && flush_head) {
        pending_cdp_msg_t* m = flush_head;
        while (m) {
            pending_cdp_msg_t* next = m->next;
            if (m->data && m->len > 0) {
                host->send_dev_tools_message(host, m->data, m->len);
            }
            free(m->data);
            free(m);
            m = next;
        }
    } else {
        pending_cdp_msg_t* m = flush_head;
        while (m) {
            pending_cdp_msg_t* next = m->next;
            free(m->data);
            free(m);
            m = next;
        }
    }
    if (host) {
        host->base.release((cef_base_ref_counted_t*)host);
    }
    cef_release(browser); /* release incoming CppToC_Wrap ref */
}

static void CEF_CALLBACK apex_ls_on_before_close(
    cef_life_span_handler_t* self,
    cef_browser_t* browser) {
    apex_lifespan_handler_t* h = (apex_lifespan_handler_t*)self;
    atomic_sub(&g_open_browsers, 1);

    if (!h->is_embedded) {
        cef_browser_t* old_b = NULL;
        mtx_lock(&g_mu);
        window_entry_t* w = find_window_locked(h->owner_id);
        if (w) {
            old_b = w->browser;
            w->browser = NULL;
        }
        mtx_unlock(&g_mu);
        if (old_b) old_b->base.release((cef_base_ref_counted_t*)old_b);
        cef_release(browser);
        return;
    }

    cef_browser_t* old_b = NULL;
    cef_registration_t* old_reg = NULL;
    cef_overlay_controller_t* old_ov = NULL;
    tab_entry_t* removed = NULL;

    mtx_lock(&g_mu);
    tab_entry_t** pp = &g_tabs;
    while (*pp) {
        if (strcmp((*pp)->tab_id, h->owner_id) == 0) {
            removed = *pp;
            *pp = removed->next;
            old_b = removed->browser;
            old_reg = removed->devtools_reg;
            old_ov = removed->overlay;
            removed->browser = NULL;
            removed->devtools_reg = NULL;
            removed->overlay = NULL;
            removed->closed = 1;
            break;
        }
        pp = &(*pp)->next;
    }
    mtx_unlock(&g_mu);

    if (old_reg) old_reg->base.release((cef_base_ref_counted_t*)old_reg);
    if (old_ov) {
        if (post_ui_delayed_task(ui_destroy_overlay_task, old_ov, 0) != 0) {
            old_ov->base.release((cef_base_ref_counted_t*)old_ov);
        }
    }
    if (old_b) old_b->base.release((cef_base_ref_counted_t*)old_b);
    if (removed) {
        free_pending_cdp(removed);
        goCEFOnTabClosed(removed->tab_id);
        free(removed->tab_id);
        free(removed->window_id);
        free(removed->last_url);
        free(removed->last_title);
        free(removed);
    }
    cef_release(browser);
}

static int CEF_CALLBACK apex_ls_do_close(
    cef_life_span_handler_t* self,
    cef_browser_t* browser) {
    apex_lifespan_handler_t* h = (apex_lifespan_handler_t*)self;
    if (h->is_embedded) {
        /* Defer overlay destruction to the next TID_UI turn to avoid re-entrant
         * widget teardown inside DoClose(), and return 1 so closing an embedded
         * tab never forwards a close event to the hosting shell CefWindow. */
        cef_overlay_controller_t* ov = NULL;
        mtx_lock(&g_mu);
        tab_entry_t* t = find_tab_locked(h->owner_id);
        if (t) {
            t->closed = 1;
            ov = t->overlay;
            t->overlay = NULL;
        }
        mtx_unlock(&g_mu);
        if (ov) {
            if (ov->is_valid(ov)) {
                ov->set_visible(ov, 0);
            }
            if (post_ui_delayed_task(ui_destroy_overlay_task, ov, 0) != 0) {
                ov->base.release((cef_base_ref_counted_t*)ov);
            }
        }
        cef_release(browser);
        return 1;
    }
    cef_release(browser);
    return 0;
}

static apex_lifespan_handler_t* new_lifespan_handler(int is_embedded, const char* owner_id) {
    apex_lifespan_handler_t* h = (apex_lifespan_handler_t*)calloc(1, sizeof(apex_lifespan_handler_t));
    if (!h) return NULL;
    INIT_BASE_REF(h, cef_life_span_handler_t, apex_ls, ref_count);
    h->is_embedded = is_embedded;
    h->owner_id = dup_str(owner_id);
    h->base.on_before_popup = apex_ls_on_before_popup;
    h->base.on_after_created = apex_ls_on_after_created;
    h->base.do_close = apex_ls_do_close;
    h->base.on_before_close = apex_ls_on_before_close;
    return h;
}

/* -------------------------------------------------------------------------
 * DragHandler (shell windows — forwards CSS -webkit-app-region to CefWindow)
 * ---------------------------------------------------------------------- */
typedef struct apex_drag_handler {
    cef_drag_handler_t base;
    cefhost_atomic_t ref_count;
    char* owner_id;
} apex_drag_handler_t;

DEFINE_REFCOUNT_METHODS(apex_drag, apex_drag_handler_t, ref_count)
static int CEF_CALLBACK apex_drag_release(cef_base_ref_counted_t* self) {
    apex_drag_handler_t* h = (apex_drag_handler_t*)self;
    int r = atomic_sub(&h->ref_count, 1);
    if (r == 0) {
        free(h->owner_id);
        free(h);
        return 1;
    }
    return 0;
}

static int CEF_CALLBACK apex_drag_on_drag_enter(
    cef_drag_handler_t* self,
    cef_browser_t* browser,
    cef_drag_data_t* dragData,
    cef_drag_operations_mask_t mask) {
    (void)self;
    (void)mask;
    cef_release(browser);
    cef_release(dragData);
    return 0;
}

static void CEF_CALLBACK apex_drag_on_draggable_regions_changed(
    cef_drag_handler_t* self,
    cef_browser_t* browser,
    cef_frame_t* frame,
    size_t regionsCount,
    cef_draggable_region_t const* regions) {
    apex_drag_handler_t* h = (apex_drag_handler_t*)self;
    cef_window_t* win = retain_window(h->owner_id);
    if (win) {
        if (!win->is_closed(win)) {
            win->set_draggable_regions(win, regionsCount, regions);
        }
        cef_release(win);
    }
    cef_release(browser);
    cef_release(frame);
}

static apex_drag_handler_t* new_drag_handler(const char* owner_id) {
    apex_drag_handler_t* h = (apex_drag_handler_t*)calloc(1, sizeof(apex_drag_handler_t));
    if (!h) return NULL;
    INIT_BASE_REF(h, cef_drag_handler_t, apex_drag, ref_count);
    h->owner_id = dup_str(owner_id);
    h->base.on_drag_enter = apex_drag_on_drag_enter;
    h->base.on_draggable_regions_changed = apex_drag_on_draggable_regions_changed;
    return h;
}

/* -------------------------------------------------------------------------
 * PermissionHandler (shell windows ONLY — loopback mic capture for Voice Mode)
 * ---------------------------------------------------------------------- */
static int is_shell_rpc_origin(const char* origin, int shell_rpc_port) {
    if (!origin || !*origin || shell_rpc_port <= 0) {
        return 0;
    }
    char expected_ip[64];
    char expected_ip_slash[64];
    char expected_lh[64];
    char expected_lh_slash[64];
    snprintf(expected_ip, sizeof(expected_ip), "http://127.0.0.1:%d", shell_rpc_port);
    snprintf(expected_ip_slash, sizeof(expected_ip_slash), "http://127.0.0.1:%d/", shell_rpc_port);
    snprintf(expected_lh, sizeof(expected_lh), "http://localhost:%d", shell_rpc_port);
    snprintf(expected_lh_slash, sizeof(expected_lh_slash), "http://localhost:%d/", shell_rpc_port);
    return str_eq_ci(origin, expected_ip) ||
           str_eq_ci(origin, expected_ip_slash) ||
           str_eq_ci(origin, expected_lh) ||
           str_eq_ci(origin, expected_lh_slash);
}

typedef struct apex_perm_handler {
    cef_permission_handler_t base;
    cefhost_atomic_t ref_count;
    char* owner_id;
} apex_perm_handler_t;

DEFINE_REFCOUNT_METHODS(apex_perm, apex_perm_handler_t, ref_count)
static int CEF_CALLBACK apex_perm_release(cef_base_ref_counted_t* self) {
    apex_perm_handler_t* h = (apex_perm_handler_t*)self;
    int r = atomic_sub(&h->ref_count, 1);
    if (r == 0) {
        free(h->owner_id);
        free(h);
        return 1;
    }
    return 0;
}

static int CEF_CALLBACK apex_perm_on_request_media_access_permission(
    cef_permission_handler_t* self,
    cef_browser_t* browser,
    cef_frame_t* frame,
    const cef_string_t* requesting_origin,
    uint32_t requested_permissions,
    cef_media_access_callback_t* callback) {
    (void)self;
    int allow = 0;
    if (requested_permissions == CEF_MEDIA_PERMISSION_DEVICE_AUDIO_CAPTURE &&
        requesting_origin) {
        char* origin = str_to_cstr(requesting_origin);
        if (origin) {
            allow = is_shell_rpc_origin(origin, g_cfg.shell_rpc_port);
            free(origin);
        }
    }
    if (callback) {
        if (allow && callback->cont) {
            callback->cont(callback, CEF_MEDIA_PERMISSION_DEVICE_AUDIO_CAPTURE);
        } else if (callback->cancel) {
            callback->cancel(callback);
        }
    }
    cef_release(browser);
    cef_release(frame);
    cef_release(callback);
    return 1;
}

static int CEF_CALLBACK apex_perm_on_show_permission_prompt(
    cef_permission_handler_t* self,
    cef_browser_t* browser,
    uint64_t prompt_id,
    const cef_string_t* requesting_origin,
    uint32_t requested_permissions,
    cef_permission_prompt_callback_t* callback) {
    (void)self;
    (void)prompt_id;
    int allow = 0;
    if (requested_permissions == CEF_PERMISSION_TYPE_MIC_STREAM &&
        requesting_origin) {
        char* origin = str_to_cstr(requesting_origin);
        if (origin) {
            allow = is_shell_rpc_origin(origin, g_cfg.shell_rpc_port);
            free(origin);
        }
    }
    if (callback && callback->cont) {
        callback->cont(callback, allow ? CEF_PERMISSION_RESULT_ACCEPT : CEF_PERMISSION_RESULT_DENY);
    }
    cef_release(browser);
    cef_release(callback);
    return 1;
}

static void CEF_CALLBACK apex_perm_on_dismiss_permission_prompt(
    cef_permission_handler_t* self,
    cef_browser_t* browser,
    uint64_t prompt_id,
    cef_permission_request_result_t result) {
    (void)self;
    (void)prompt_id;
    (void)result;
    cef_release(browser);
}

static apex_perm_handler_t* new_perm_handler(const char* owner_id) {
    apex_perm_handler_t* h = (apex_perm_handler_t*)calloc(1, sizeof(apex_perm_handler_t));
    if (!h) return NULL;
    INIT_BASE_REF(h, cef_permission_handler_t, apex_perm, ref_count);
    h->owner_id = dup_str(owner_id);
    h->base.on_request_media_access_permission = apex_perm_on_request_media_access_permission;
    h->base.on_show_permission_prompt = apex_perm_on_show_permission_prompt;
    h->base.on_dismiss_permission_prompt = apex_perm_on_dismiss_permission_prompt;
    return h;
}

/* -------------------------------------------------------------------------
 * KeyboardHandler (embedded tabs — forwards ApexCode shell keybinds to host)
 * ---------------------------------------------------------------------- */
typedef struct apex_kbd_handler {
    cef_keyboard_handler_t base;
    cefhost_atomic_t ref_count;
    char* tab_id;
} apex_kbd_handler_t;

DEFINE_REFCOUNT_METHODS(apex_kbd, apex_kbd_handler_t, ref_count)
static int CEF_CALLBACK apex_kbd_release(cef_base_ref_counted_t* self) {
    apex_kbd_handler_t* h = (apex_kbd_handler_t*)self;
    int r = atomic_sub(&h->ref_count, 1);
    if (r == 0) {
        free(h->tab_id);
        free(h);
        return 1;
    }
    return 0;
}

/* Matches ApexCode shell keybinds (commands.ts resolveLayoutShortcut + Cmd/Ctrl+L URL focus)
 * so an active embedded Chromium tab never swallows app navigation/tab/pane/window keybinds.
 * Standard web editing keys (Cmd/Ctrl+C/V/X/A/Z/F/R, plain Tab/Shift+Tab, text input) pass through. */
static const char* match_embedded_shell_shortcut(
    const cef_key_event_t* ev,
    int* out_meta,
    int* out_ctrl,
    int* out_alt,
    int* out_shift,
    int* out_focus_shell) {
    if (!ev) return NULL;
    uint32_t mods = ev->modifiers;
    int shift = (mods & EVENTFLAG_SHIFT_DOWN) != 0;
    int ctrl = (mods & EVENTFLAG_CONTROL_DOWN) != 0;
    int alt = (mods & EVENTFLAG_ALT_DOWN) != 0;
    int cmd = (mods & EVENTFLAG_COMMAND_DOWN) != 0;
    int vk = ev->windows_key_code;
    cef_char_t uc = ev->unmodified_character;

    *out_meta = cmd;
    *out_ctrl = ctrl;
    *out_alt = alt;
    *out_shift = shift;
    *out_focus_shell = 1;

    /* Ctrl+Tab / Ctrl+Shift+Tab cycles workspace tabs on all platforms. */
    if (ctrl && !cmd && !alt && vk == 0x09) {
        return "Tab";
    }
    /* Ctrl+` (Ctrl+~) opens the top quick-jump console on all platforms. */
    if (ctrl && !cmd && !alt && !shift && (vk == 0xC0 || uc == '`' || uc == '~')) {
        return "`";
    }

#if defined(__APPLE__)
    int primary = cmd && !ctrl;
    /* Cmd+Option+Arrow moves pane focus without colliding with Option+Arrow word nav. */
    if (cmd && alt && !ctrl && !shift) {
        switch (vk) {
            case 0x25: return "ArrowLeft";
            case 0x26: return "ArrowUp";
            case 0x27: return "ArrowRight";
            case 0x28: return "ArrowDown";
        }
    }
#else
    int primary = ctrl && !cmd;
    if (alt && !ctrl && !cmd && !shift) {
        switch (vk) {
            case 0x25: return "ArrowLeft";
            case 0x26: return "ArrowUp";
            case 0x27: return "ArrowRight";
            case 0x28: return "ArrowDown";
        }
    }
#endif

    if (!primary || alt) {
        return NULL;
    }

    if (!shift && vk == 'W') return "w";
    if (vk == 'T') return shift ? "T" : "t";
    if (!shift && vk == 'L') return "l";
    if (vk == 'D') return shift ? "D" : "d";
    if (vk == 'B') { *out_focus_shell = 0; return shift ? "B" : "b"; }
    if (!shift && vk == 'K') return "k";
    if (shift && vk == 'S') { *out_focus_shell = 0; return "S"; }
    if (shift && vk == 'O') { *out_focus_shell = 0; return "O"; }
    if (shift && vk == 0x0D) { *out_focus_shell = 0; return "Enter"; }
    if (!shift && (vk == 0xBC || uc == ',')) return ",";
    if (!shift && (vk == 0xDB || uc == '[')) { *out_focus_shell = 0; return "["; }
    if (!shift && (vk == 0xDD || uc == ']')) { *out_focus_shell = 0; return "]"; }
    if (vk == 0xBB || uc == '=' || uc == '+') { *out_focus_shell = 0; return "="; }
    if (vk == 0xBD || uc == '-' || uc == '_') { *out_focus_shell = 0; return "-"; }
    if (!shift && vk == '0') { *out_focus_shell = 0; return "0"; }
    if (!shift && vk >= '1' && vk <= '9') {
        static const char* digits[9] = {"1", "2", "3", "4", "5", "6", "7", "8", "9"};
        return digits[vk - '1'];
    }
    return NULL;
}

static int CEF_CALLBACK apex_kbd_on_pre_key_event(
    cef_keyboard_handler_t* self,
    cef_browser_t* browser,
    const cef_key_event_t* event,
    cef_event_handle_t os_event,
    int* is_keyboard_shortcut) {
    (void)os_event;
    (void)is_keyboard_shortcut;
    apex_kbd_handler_t* h = (apex_kbd_handler_t*)self;
    int handled = 0;

    if (event && (event->type == KEYEVENT_RAWKEYDOWN ||
                  event->type == KEYEVENT_KEYDOWN ||
                  event->type == KEYEVENT_CHAR)) {
        int meta = 0, ctrl = 0, alt = 0, shift = 0, focus_shell = 0;
        const char* key = match_embedded_shell_shortcut(
            event, &meta, &ctrl, &alt, &shift, &focus_shell);
        if (key) {
            handled = 1;
            /* Dispatch once on RAWKEYDOWN; swallow matching KEYDOWN/CHAR so the
             * embedded page never double-processes or beeps. */
            if (event->type == KEYEVENT_RAWKEYDOWN) {
                cef_browser_t* shell_br = NULL;
                mtx_lock(&g_mu);
                tab_entry_t* t = find_tab_locked(h->tab_id);
                const char* wid = (t && t->window_id && *t->window_id) ? t->window_id : "main";
                window_entry_t* w = find_window_locked(wid);
                if (w && w->browser) {
                    shell_br = w->browser;
                    shell_br->base.add_ref((cef_base_ref_counted_t*)shell_br);
                }
                mtx_unlock(&g_mu);

                if (shell_br) {
                    if (focus_shell && !is_background_mode() && cefhost_platform_app_is_active()) {
                        cef_browser_host_t* shost = shell_br->get_host(shell_br);
                        if (shost) {
                            shost->set_focus(shost, 1);
                            shost->base.release((cef_base_ref_counted_t*)shost);
                        }
                    }
                    cef_frame_t* frame = shell_br->get_main_frame(shell_br);
                    if (frame) {
                        char js[384];
                        snprintf(js, sizeof(js),
                                 "window.dispatchEvent(new KeyboardEvent('keydown',{"
                                 "key:'%s',metaKey:%s,ctrlKey:%s,altKey:%s,shiftKey:%s,"
                                 "bubbles:true,cancelable:true}));",
                                 key,
                                 meta ? "true" : "false",
                                 ctrl ? "true" : "false",
                                 alt ? "true" : "false",
                                 shift ? "true" : "false");
                        cef_string_t code_s, url_s;
                        str_from_utf8(js, &code_s);
                        str_from_utf8("", &url_s);
                        frame->execute_java_script(frame, &code_s, &url_s, 0);
                        str_clear(&code_s);
                        str_clear(&url_s);
                        frame->base.release((cef_base_ref_counted_t*)frame);
                    }
                    shell_br->base.release((cef_base_ref_counted_t*)shell_br);
                }
            }
        }
    }

    cef_release(browser);
    return handled;
}

static apex_kbd_handler_t* new_kbd_handler(const char* tab_id) {
    apex_kbd_handler_t* h = (apex_kbd_handler_t*)calloc(1, sizeof(apex_kbd_handler_t));
    if (!h) return NULL;
    INIT_BASE_REF(h, cef_keyboard_handler_t, apex_kbd, ref_count);
    h->tab_id = dup_str(tab_id);
    h->base.on_pre_key_event = apex_kbd_on_pre_key_event;
    return h;
}

/* -------------------------------------------------------------------------
 * Client (shell window or embedded tab)
 * ---------------------------------------------------------------------- */
typedef struct apex_client {
    cef_client_t base;
    cefhost_atomic_t ref_count;
    apex_lifespan_handler_t* lifespan;
    apex_display_handler_t* display;
    apex_drag_handler_t* drag;
    apex_perm_handler_t* permission;
    apex_kbd_handler_t* keyboard;
    apex_req_handler_t* request;
} apex_client_t;

DEFINE_REFCOUNT_METHODS(apex_cli, apex_client_t, ref_count)
static int CEF_CALLBACK apex_cli_release(cef_base_ref_counted_t* self) {
    apex_client_t* c = (apex_client_t*)self;
    int r = atomic_sub(&c->ref_count, 1);
    if (r == 0) {
        if (c->lifespan) apex_ls_release((cef_base_ref_counted_t*)c->lifespan);
        if (c->display) apex_disp_release((cef_base_ref_counted_t*)c->display);
        if (c->drag) apex_drag_release((cef_base_ref_counted_t*)c->drag);
        if (c->permission) apex_perm_release((cef_base_ref_counted_t*)c->permission);
        if (c->keyboard) apex_kbd_release((cef_base_ref_counted_t*)c->keyboard);
        if (c->request) apex_req_release((cef_base_ref_counted_t*)c->request);
        free(c);
        return 1;
    }
    return 0;
}

static cef_life_span_handler_t* CEF_CALLBACK apex_cli_get_lifespan(cef_client_t* self) {
    apex_client_t* c = (apex_client_t*)self;
    if (!c->lifespan) return NULL;
    apex_ls_add_ref((cef_base_ref_counted_t*)c->lifespan);
    return &c->lifespan->base;
}

static cef_display_handler_t* CEF_CALLBACK apex_cli_get_display(cef_client_t* self) {
    apex_client_t* c = (apex_client_t*)self;
    if (!c->display) return NULL;
    apex_disp_add_ref((cef_base_ref_counted_t*)c->display);
    return &c->display->base;
}

static cef_drag_handler_t* CEF_CALLBACK apex_cli_get_drag(cef_client_t* self) {
    apex_client_t* c = (apex_client_t*)self;
    if (!c->drag) return NULL;
    apex_drag_add_ref((cef_base_ref_counted_t*)c->drag);
    return &c->drag->base;
}

static cef_permission_handler_t* CEF_CALLBACK apex_cli_get_permission(cef_client_t* self) {
    apex_client_t* c = (apex_client_t*)self;
    if (!c->permission) return NULL;
    apex_perm_add_ref((cef_base_ref_counted_t*)c->permission);
    return &c->permission->base;
}

static cef_keyboard_handler_t* CEF_CALLBACK apex_cli_get_keyboard(cef_client_t* self) {
    apex_client_t* c = (apex_client_t*)self;
    if (!c->keyboard) return NULL;
    apex_kbd_add_ref((cef_base_ref_counted_t*)c->keyboard);
    return &c->keyboard->base;
}

static cef_request_handler_t* CEF_CALLBACK apex_cli_get_request(cef_client_t* self) {
    apex_client_t* c = (apex_client_t*)self;
    if (!c->request) return NULL;
    apex_req_add_ref((cef_base_ref_counted_t*)c->request);
    return &c->request->base;
}

static apex_client_t* new_client(int is_embedded, const char* owner_id) {
    apex_client_t* c = (apex_client_t*)calloc(1, sizeof(apex_client_t));
    if (!c) return NULL;
    INIT_BASE_REF(c, cef_client_t, apex_cli, ref_count);
    c->lifespan = new_lifespan_handler(is_embedded, owner_id);
    if (is_embedded) {
        c->display = new_display_handler(owner_id);
        c->keyboard = new_kbd_handler(owner_id);
    } else {
        c->drag = new_drag_handler(owner_id);
        c->permission = new_perm_handler(owner_id);
    }
    c->request = new_req_handler(is_embedded, owner_id);
    c->base.get_life_span_handler = apex_cli_get_lifespan;
    c->base.get_display_handler = apex_cli_get_display;
    c->base.get_drag_handler = apex_cli_get_drag;
    c->base.get_permission_handler = apex_cli_get_permission;
    c->base.get_keyboard_handler = apex_cli_get_keyboard;
    c->base.get_request_handler = apex_cli_get_request;
    return c;
}

/* -------------------------------------------------------------------------
 * BrowserViewDelegate (Alloy runtime style)
 * ---------------------------------------------------------------------- */
typedef struct apex_bv_delegate {
    cef_browser_view_delegate_t base;
    cefhost_atomic_t ref_count;
    int pref_w;
    int pref_h;
} apex_bv_delegate_t;

DEFINE_REFCOUNT_METHODS(apex_bvd, apex_bv_delegate_t, ref_count)
static int CEF_CALLBACK apex_bvd_release(cef_base_ref_counted_t* self) {
    apex_bv_delegate_t* d = (apex_bv_delegate_t*)self;
    int r = atomic_sub(&d->ref_count, 1);
    if (r == 0) {
        free(d);
        return 1;
    }
    return 0;
}

static cef_size_t CEF_CALLBACK apex_bvd_get_preferred_size(
    cef_view_delegate_t* self,
    cef_view_t* view) {
    apex_bv_delegate_t* d = (apex_bv_delegate_t*)self;
    cef_size_t sz = {d->pref_w > 0 ? d->pref_w : 1280, d->pref_h > 0 ? d->pref_h : 800};
    cef_release(view);
    return sz;
}

static cef_runtime_style_t CEF_CALLBACK apex_bvd_get_runtime_style(cef_browser_view_delegate_t* self) {
    (void)self;
    return CEF_RUNTIME_STYLE_ALLOY;
}

static int CEF_CALLBACK apex_bvd_on_popup_created(
    cef_browser_view_delegate_t* self,
    cef_browser_view_t* browser_view,
    cef_browser_view_t* popup_browser_view,
    int is_devtools) {
    (void)self;
    cef_release(browser_view);
    cef_release(popup_browser_view);
    /* Allow DevTools popup windows to use CEF's default top-level window; block others. */
    return is_devtools ? 0 : 1;
}

static apex_bv_delegate_t* new_bv_delegate_sized(int pref_w, int pref_h) {
    apex_bv_delegate_t* d = (apex_bv_delegate_t*)calloc(1, sizeof(apex_bv_delegate_t));
    if (!d) return NULL;
    INIT_SUB_BASE_REF(d, cef_browser_view_delegate_t, apex_bvd, ref_count);
    d->pref_w = pref_w;
    d->pref_h = pref_h;
    if (pref_w > 0 && pref_h > 0) {
        d->base.base.get_preferred_size = apex_bvd_get_preferred_size;
    }
    d->base.get_browser_runtime_style = apex_bvd_get_runtime_style;
    d->base.on_popup_browser_view_created = apex_bvd_on_popup_created;
    return d;
}

static apex_bv_delegate_t* new_bv_delegate(void) {
    return new_bv_delegate_sized(0, 0);
}

/* -------------------------------------------------------------------------
 * WindowDelegate (top-level shell windows)
 * ---------------------------------------------------------------------- */
typedef struct apex_win_delegate {
    cef_window_delegate_t base;
    cefhost_atomic_t ref_count;
    char* id;
    char* title;
    cef_browser_view_t* browser_view;
    int x, y, width, height;
    int min_w, min_h;
    int has_pos;
} apex_win_delegate_t;

DEFINE_REFCOUNT_METHODS(apex_wd, apex_win_delegate_t, ref_count)
static int CEF_CALLBACK apex_wd_release(cef_base_ref_counted_t* self) {
    apex_win_delegate_t* d = (apex_win_delegate_t*)self;
    int r = atomic_sub(&d->ref_count, 1);
    if (r == 0) {
        if (d->browser_view) {
            cef_base_ref_counted_t* vb = (cef_base_ref_counted_t*)d->browser_view;
            vb->release(vb);
        }
        free(d->id);
        free(d->title);
        free(d);
        return 1;
    }
    return 0;
}

static int is_background_mode(void) {
    const char* bg = getenv("APEXCODE_BACKGROUND");
    if (bg && strcmp(bg, "1") == 0) return 1;
    const char* na = getenv("APEXCODE_NO_ACTIVATE");
    if (na && strcmp(na, "1") == 0) return 1;
    return 0;
}

static cef_show_state_t CEF_CALLBACK apex_wd_get_initial_show_state(cef_window_delegate_t* self, cef_window_t* window) {
    (void)self;
    cef_release(window);
    if (is_background_mode()) {
#if defined(__APPLE__)
        return CEF_SHOW_STATE_HIDDEN;
#else
        return CEF_SHOW_STATE_MINIMIZED;
#endif
    }
    return CEF_SHOW_STATE_NORMAL;
}

static void CEF_CALLBACK apex_wd_on_window_created(cef_window_delegate_t* self, cef_window_t* window) {
    apex_win_delegate_t* d = (apex_win_delegate_t*)self;
    if (!window) return;

    cef_base_ref_counted_t* wb = (cef_base_ref_counted_t*)window;
    wb->add_ref(wb);

    mtx_lock(&g_mu);
    window_entry_t* existing = find_window_locked(d->id);
    if (existing) {
        if (existing->window) {
            cef_base_ref_counted_t* oldw = (cef_base_ref_counted_t*)existing->window;
            oldw->release(oldw);
        }
        existing->window = window;
    } else {
        window_entry_t* entry = (window_entry_t*)calloc(1, sizeof(window_entry_t));
        if (entry) {
            entry->id = dup_str(d->id);
            entry->window = window;
            entry->next = g_windows;
            g_windows = entry;
        } else {
            wb->release(wb);
        }
    }
    mtx_unlock(&g_mu);

    cef_panel_t* panel = &window->base;
    cef_view_t* win_view = &panel->base;
    win_view->set_background_color(win_view, g_cfg.background_color);
    if (d->browser_view) {
        /* CEF consumes browser_view's ref (CToCpp_Unwrap semantics). */
        panel->add_child_view(panel, &d->browser_view->base);
        d->browser_view = NULL;
    }

    cef_string_t st;
    str_from_utf8(d->title, &st);
    window->set_title(window, &st);
    str_clear(&st);

#if defined(_WIN32)
    cefhost_platform_configure_window((void*)window->get_window_handle(window));
#endif

    if (d->has_pos) {
        cef_rect_t rect = {d->x, d->y, d->width, d->height};
        win_view->set_bounds(win_view, &rect);
    } else {
        cef_size_t sz = {d->width > 0 ? d->width : 1280, d->height > 0 ? d->height : 800};
        window->center_window(window, &sz);
    }

    if (!is_background_mode()) {
        window->show(window);
    }
    cef_release(window); /* release incoming CppToC_Wrap ref (retained ref lives in g_windows) */
}

static void CEF_CALLBACK apex_wd_on_window_closing(cef_window_delegate_t* self, cef_window_t* window) {
    apex_win_delegate_t* d = (apex_win_delegate_t*)self;
    goCEFOnWindowClosing(d->id);
    cef_release(window);
}

static void CEF_CALLBACK apex_wd_on_window_destroyed(cef_window_delegate_t* self, cef_window_t* window) {
    (void)window;
    apex_win_delegate_t* d = (apex_win_delegate_t*)self;

    /* Destroy any embedded overlays hosted in this window before releasing window ref. */
    mtx_lock(&g_mu);
    int ov_cap = 0;
    for (tab_entry_t* t = g_tabs; t; t = t->next) {
        if (t->window_id && strcmp(t->window_id, d->id) == 0 && t->overlay) ov_cap++;
    }
    cef_overlay_controller_t** ovs = ov_cap > 0
        ? (cef_overlay_controller_t**)calloc((size_t)ov_cap, sizeof(cef_overlay_controller_t*))
        : NULL;
    int ov_count = 0;
    if (ovs) {
        for (tab_entry_t* t = g_tabs; t; t = t->next) {
            if (t->window_id && strcmp(t->window_id, d->id) == 0 && t->overlay) {
                ovs[ov_count++] = t->overlay;
                t->overlay = NULL;
            }
        }
    }

    window_entry_t* removed = NULL;
    window_entry_t** pp = &g_windows;
    while (*pp) {
        if (strcmp((*pp)->id, d->id) == 0) {
            removed = *pp;
            *pp = removed->next;
            break;
        }
        pp = &(*pp)->next;
    }
    mtx_unlock(&g_mu);

    for (int i = 0; i < ov_count; i++) {
        if (ovs[i]->is_valid(ovs[i])) {
            ovs[i]->destroy(ovs[i]);
        }
        ovs[i]->base.release((cef_base_ref_counted_t*)ovs[i]);
    }
    free(ovs);

    if (removed) {
        if (removed->browser) {
            removed->browser->base.release((cef_base_ref_counted_t*)removed->browser);
        }
        if (removed->window) {
            cef_base_ref_counted_t* wb = (cef_base_ref_counted_t*)removed->window;
            wb->release(wb);
        }
        free(removed->id);
        free(removed);
    }
    cef_release(window);
}

static void CEF_CALLBACK apex_wd_on_bounds_changed(
    cef_window_delegate_t* self,
    cef_window_t* window,
    const cef_rect_t* new_bounds) {
    if (window && new_bounds) {
        apex_win_delegate_t* d = (apex_win_delegate_t*)self;
        int64_t display_id = 0;
        cef_display_t* disp = window->get_display(window);
        if (disp) {
            display_id = disp->get_id(disp);
            disp->base.release((cef_base_ref_counted_t*)disp);
        }
        goCEFOnWindowBoundsChanged(d->id, new_bounds->x, new_bounds->y,
                                   new_bounds->width, new_bounds->height, display_id);
    }
    cef_release(window);
}

static cef_rect_t CEF_CALLBACK apex_wd_get_initial_bounds(cef_window_delegate_t* self, cef_window_t* window) {
    apex_win_delegate_t* d = (apex_win_delegate_t*)self;
    cef_rect_t r = {
        d->has_pos ? d->x : 0,
        d->has_pos ? d->y : 0,
        d->width > 0 ? d->width : 1280,
        d->height > 0 ? d->height : 800
    };
    cef_release(window);
    return r;
}

static cef_size_t CEF_CALLBACK apex_wd_get_minimum_size(cef_view_delegate_t* self, cef_view_t* view) {
    apex_win_delegate_t* d = (apex_win_delegate_t*)self;
    cef_size_t s = {d->min_w > 0 ? d->min_w : 640, d->min_h > 0 ? d->min_h : 400};
    cef_release(view);
    return s;
}

static cef_size_t CEF_CALLBACK apex_wd_get_preferred_size(cef_view_delegate_t* self, cef_view_t* view) {
    apex_win_delegate_t* d = (apex_win_delegate_t*)self;
    cef_size_t s = {d->width > 0 ? d->width : 1280, d->height > 0 ? d->height : 800};
    cef_release(view);
    return s;
}

static int CEF_CALLBACK apex_wd_is_frameless(cef_window_delegate_t* self, cef_window_t* window) {
    (void)self;
    cef_release(window);
    return g_cfg.frameless ? 1 : 0;
}

static int CEF_CALLBACK apex_wd_with_std_buttons(cef_window_delegate_t* self, cef_window_t* window) {
    (void)self;
    cef_release(window);
#if defined(__APPLE__)
    return 1;
#else
    return 0;
#endif
}

#if defined(__APPLE__)
static int CEF_CALLBACK apex_wd_get_titlebar_height(
    cef_window_delegate_t* self,
    cef_window_t* window,
    float* titlebar_height) {
    (void)self;
    cef_release(window);
    if (titlebar_height) {
        /* Matches prefs.ts --topbar-min-height (48pt) so macOS traffic lights center vertically
         * inside the integrated topbar at 48 / 2 = 24pt. */
        *titlebar_height = 48.0f;
    }
    return 1;
}

static cef_state_t CEF_CALLBACK apex_wd_accepts_first_mouse(
    cef_window_delegate_t* self,
    cef_window_t* window) {
    (void)self;
    cef_release(window);
    return STATE_ENABLED;
}
#endif

static int CEF_CALLBACK apex_wd_true(cef_window_delegate_t* self, cef_window_t* window) {
    (void)self;
    cef_release(window);
    return 1;
}

static cef_runtime_style_t CEF_CALLBACK apex_wd_get_runtime_style(cef_window_delegate_t* self) {
    (void)self;
    return CEF_RUNTIME_STYLE_ALLOY;
}

/* -------------------------------------------------------------------------
 * UI-thread window & tab operations
 * ---------------------------------------------------------------------- */
typedef struct open_win_arg {
    char* id;
    char* title;
    char* url;
    int x, y, width, height, min_w, min_h, has_pos;
} open_win_arg_t;

static void ui_open_window(void* raw) {
    open_win_arg_t* a = (open_win_arg_t*)raw;
    if (!a || atomic_load(&g_shutting_down)) {
        if (a) { free(a->id); free(a->title); free(a->url); free(a); }
        return;
    }

    apex_client_t* client = new_client(0, a->id);
    apex_bv_delegate_t* bvd = new_bv_delegate();
    cef_string_t url_s;
    str_from_utf8(a->url, &url_s);
    cef_browser_settings_t bs;
    memset(&bs, 0, sizeof(bs));
    bs.size = sizeof(bs);
    bs.background_color = g_cfg.background_color;

    cef_browser_view_t* bv = p_cef_browser_view_create(
        &client->base, &url_s, &bs, NULL, NULL, &bvd->base);
    str_clear(&url_s);
    /* CEF takes ownership of client's and bvd's initial refs. */

    if (!bv) {
        ceflog("cefhost: failed to create browser_view for window %s", a->id);
        free(a->id); free(a->title); free(a->url); free(a);
        return;
    }

    apex_win_delegate_t* wd = (apex_win_delegate_t*)calloc(1, sizeof(apex_win_delegate_t));
    if (!wd) {
        cef_base_ref_counted_t* bvb = (cef_base_ref_counted_t*)bv;
        bvb->release(bvb);
        free(a->id); free(a->title); free(a->url); free(a);
        return;
    }
    INIT_SUB_BASE_REF(wd, cef_window_delegate_t, apex_wd, ref_count);
    wd->id = a->id;
    wd->title = a->title;
    wd->browser_view = bv; /* ownership transferred */
    wd->x = a->x;
    wd->y = a->y;
    wd->width = a->width;
    wd->height = a->height;
    wd->min_w = a->min_w;
    wd->min_h = a->min_h;
    wd->has_pos = a->has_pos;
    free(a->url);
    free(a);

    wd->base.base.base.get_preferred_size = apex_wd_get_preferred_size;
    wd->base.base.base.get_minimum_size = apex_wd_get_minimum_size;
    wd->base.on_window_created = apex_wd_on_window_created;
    wd->base.on_window_closing = apex_wd_on_window_closing;
    wd->base.on_window_destroyed = apex_wd_on_window_destroyed;
    wd->base.on_window_bounds_changed = apex_wd_on_bounds_changed;
    wd->base.get_initial_bounds = apex_wd_get_initial_bounds;
    wd->base.get_initial_show_state = apex_wd_get_initial_show_state;
    wd->base.is_frameless = apex_wd_is_frameless;
    wd->base.with_standard_window_buttons = apex_wd_with_std_buttons;
#if defined(__APPLE__)
    wd->base.get_titlebar_height = apex_wd_get_titlebar_height;
    wd->base.accepts_first_mouse = apex_wd_accepts_first_mouse;
#endif
    wd->base.can_resize = apex_wd_true;
    wd->base.can_maximize = apex_wd_true;
    wd->base.can_minimize = apex_wd_true;
    wd->base.can_close = apex_wd_true;
    wd->base.get_window_runtime_style = apex_wd_get_runtime_style;

    cef_window_t* win = p_cef_window_create_top_level(&wd->base);
    /* CEF takes ownership of wd's initial ref. */
    if (win) {
        /* Release local ref returned by create_top_level; on_window_created retained its own ref. */
        cef_base_ref_counted_t* wb = (cef_base_ref_counted_t*)win;
        wb->release(wb);
    }
}

typedef struct win_str_arg {
    char* id;
    char* val;
    int x, y, w, h, flag;
    double dval;
} win_str_arg_t;

static void free_win_str_arg(win_str_arg_t* a) {
    if (!a) return;
    free(a->id);
    free(a->val);
    free(a);
}

static cef_window_t* retain_window(const char* id) {
    cef_window_t* out = NULL;
    mtx_lock(&g_mu);
    window_entry_t* w = find_window_locked(id);
    if (w && w->window) {
        out = w->window;
        cef_base_ref_counted_t* wb = (cef_base_ref_counted_t*)out;
        wb->add_ref(wb);
    }
    mtx_unlock(&g_mu);
    return out;
}

static void ui_close_window(void* raw) {
    win_str_arg_t* a = (win_str_arg_t*)raw;
    cef_window_t* win = retain_window(a->id);
    if (win) {
        if (!win->is_closed(win)) {
            win->close(win);
        }
        cef_base_ref_counted_t* wb = (cef_base_ref_counted_t*)win;
        wb->release(wb);
    }
    free_win_str_arg(a);
}

static void ui_focus_window(void* raw) {
    win_str_arg_t* a = (win_str_arg_t*)raw;
    cef_window_t* win = retain_window(a->id);
    if (win) {
        /* Never steal OS focus from other apps/agents; only raise/activate among
         * ApexCode's own windows when the user already has ApexCode active. */
        if (!win->is_closed(win) && !is_background_mode() && cefhost_platform_app_is_active()) {
            if (win->is_minimized(win)) win->restore(win);
            win->show(win);
            win->activate(win);
        }
        cef_base_ref_counted_t* wb = (cef_base_ref_counted_t*)win;
        wb->release(wb);
    }
    free_win_str_arg(a);
}

static void ui_set_title(void* raw) {
    win_str_arg_t* a = (win_str_arg_t*)raw;
    cef_window_t* win = retain_window(a->id);
    if (win) {
        if (!win->is_closed(win)) {
            cef_string_t st;
            str_from_utf8(a->val, &st);
            win->set_title(win, &st);
            str_clear(&st);
        }
        cef_base_ref_counted_t* wb = (cef_base_ref_counted_t*)win;
        wb->release(wb);
    }
    free_win_str_arg(a);
}

static void ui_minimize(void* raw) {
    win_str_arg_t* a = (win_str_arg_t*)raw;
    cef_window_t* win = retain_window(a->id);
    if (win) {
        if (!win->is_closed(win)) win->minimize(win);
        cef_base_ref_counted_t* wb = (cef_base_ref_counted_t*)win;
        wb->release(wb);
    }
    free_win_str_arg(a);
}

static void ui_toggle_maximize(void* raw) {
    win_str_arg_t* a = (win_str_arg_t*)raw;
    cef_window_t* win = retain_window(a->id);
    if (win) {
        if (!win->is_closed(win)) {
            if (win->is_maximized(win)) win->restore(win);
            else win->maximize(win);
        }
        cef_base_ref_counted_t* wb = (cef_base_ref_counted_t*)win;
        wb->release(wb);
    }
    free_win_str_arg(a);
}

static void ui_set_bounds(void* raw) {
    win_str_arg_t* a = (win_str_arg_t*)raw;
    cef_window_t* win = retain_window(a->id);
    if (win) {
        if (!win->is_closed(win)) {
            cef_view_t* v = &win->base.base;
            if (a->flag) {
                cef_rect_t r = {a->x, a->y, a->w, a->h};
                v->set_bounds(v, &r);
            } else {
                cef_size_t sz = {a->w, a->h};
                v->set_size(v, &sz);
            }
        }
        cef_base_ref_counted_t* wb = (cef_base_ref_counted_t*)win;
        wb->release(wb);
    }
    free_win_str_arg(a);
}

static void ui_set_all_zoom(void* raw) {
    win_str_arg_t* a = (win_str_arg_t*)raw;
    double z = a->dval;
    free_win_str_arg(a);

    mtx_lock(&g_mu);
    g_zoom_level = z;
    /* Snapshot browser refs safely. */
    int cap = 0;
    for (window_entry_t* w = g_windows; w; w = w->next) cap++;
    cef_browser_t** list = cap > 0 ? (cef_browser_t**)calloc((size_t)cap, sizeof(cef_browser_t*)) : NULL;
    int count = 0;
    if (list) {
        for (window_entry_t* w = g_windows; w; w = w->next) {
            if (w->browser) {
                w->browser->base.add_ref((cef_base_ref_counted_t*)w->browser);
                list[count++] = w->browser;
            }
        }
    }
    mtx_unlock(&g_mu);

    for (int i = 0; i < count; i++) {
        cef_browser_host_t* host = list[i]->get_host(list[i]);
        if (host) {
            host->set_zoom_level(host, z);
            host->base.release((cef_base_ref_counted_t*)host);
        }
        list[i]->base.release((cef_base_ref_counted_t*)list[i]);
    }
    free(list);
}

static void ui_exec_js(void* raw) {
    win_str_arg_t* a = (win_str_arg_t*)raw;
    cef_browser_t* br = NULL;
    mtx_lock(&g_mu);
    window_entry_t* w = find_window_locked(a->id);
    if (w && w->browser) {
        br = w->browser;
        br->base.add_ref((cef_base_ref_counted_t*)br);
    }
    mtx_unlock(&g_mu);

    if (br) {
        cef_frame_t* frame = br->get_main_frame(br);
        if (frame) {
            cef_string_t code_s, url_s;
            str_from_utf8(a->val, &code_s);
            str_from_utf8("", &url_s);
            frame->execute_java_script(frame, &code_s, &url_s, 0);
            str_clear(&code_s);
            str_clear(&url_s);
            frame->base.release((cef_base_ref_counted_t*)frame);
        }
        br->base.release((cef_base_ref_counted_t*)br);
    }
    free_win_str_arg(a);
}

#define CEFHOST_MAX_DISPLAYS 32

typedef struct get_displays_arg {
    cefhost_atomic_t ref_count;
    cefhost_display_t results[CEFHOST_MAX_DISPLAYS];
    int max_count;
    int count;
    int done;
    cefhost_mutex_t mu;
    cefhost_cond_t cond;
} get_displays_arg_t;

static void get_displays_arg_release(get_displays_arg_t* a) {
    if (!a) return;
    if (atomic_sub(&a->ref_count, 1) == 0) {
        cnd_destroy(&a->cond);
        mtx_destroy(&a->mu);
        free(a);
    }
}

static void ui_get_displays(void* raw) {
    get_displays_arg_t* a = (get_displays_arg_t*)raw;
    if (!a) return;
    int n = 0;
    if (p_cef_display_get_count && p_cef_display_get_primary && p_cef_display_get_alls) {
        size_t total = p_cef_display_get_count();
        int cap = a->max_count;
        if (cap > CEFHOST_MAX_DISPLAYS) cap = CEFHOST_MAX_DISPLAYS;
        if (total > 0 && cap > 0) {
            int64_t primary_id = 0;
            cef_display_t* prim = p_cef_display_get_primary();
            if (prim) {
                primary_id = prim->get_id(prim);
                prim->base.release((cef_base_ref_counted_t*)prim);
            }
            cef_display_t** arr = (cef_display_t**)calloc(total, sizeof(cef_display_t*));
            if (arr) {
                size_t cnt = total;
                p_cef_display_get_alls(&cnt, arr);
                for (size_t i = 0; i < cnt; i++) {
                    if (!arr[i]) continue;
                    if (n < cap) {
                        cef_rect_t wa = arr[i]->get_work_area(arr[i]);
                        int64_t id = arr[i]->get_id(arr[i]);
                        a->results[n].id = id;
                        a->results[n].x = wa.x;
                        a->results[n].y = wa.y;
                        a->results[n].width = wa.width;
                        a->results[n].height = wa.height;
                        a->results[n].is_primary = (id == primary_id) ? 1 : 0;
                        n++;
                    }
                    arr[i]->base.release((cef_base_ref_counted_t*)arr[i]);
                }
                free(arr);
            }
        }
    }
    mtx_lock(&a->mu);
    a->count = n;
    a->done = 1;
    cnd_signal(&a->cond);
    mtx_unlock(&a->mu);
    get_displays_arg_release(a);
}

/* -------------------------------------------------------------------------
 * Isolated RequestContext factory (NEVER shares shell's global context!)
 * ---------------------------------------------------------------------- */
static cef_request_context_t* get_or_create_embedded_ctx(const char* cache_path) {
    /* Ephemeral tabs (empty cache_path): ALWAYS create a brand-new incognito context. */
    if (!cache_path || !*cache_path) {
        cef_request_context_settings_t cs;
        memset(&cs, 0, sizeof(cs));
        cs.size = sizeof(cs);
        return p_cef_request_context_create_context(&cs, NULL);
    }

    mtx_lock(&g_mu);
    for (ctx_cache_entry_t* e = g_ctx_cache; e; e = e->next) {
        if (strcmp(e->cache_path, cache_path) == 0 && e->ctx) {
            cef_request_context_t* c = e->ctx;
            cef_base_ref_counted_t* cb = (cef_base_ref_counted_t*)c;
            cb->add_ref(cb);
            mtx_unlock(&g_mu);
            return c;
        }
    }
    mtx_unlock(&g_mu);

    cef_request_context_settings_t cs;
    memset(&cs, 0, sizeof(cs));
    cs.size = sizeof(cs);
    str_from_utf8(cache_path, &cs.cache_path);
    cs.persist_session_cookies = 1;
    cef_request_context_t* ctx = p_cef_request_context_create_context(&cs, NULL);
    str_clear(&cs.cache_path);
    if (!ctx) {
        /* NEVER return NULL (which would share the shell's global RequestContext):
         * fall back to an isolated incognito RequestContext. */
        ceflog("cefhost: failed to create profile RequestContext at %s; falling back to incognito", cache_path);
        cef_request_context_settings_t incog;
        memset(&incog, 0, sizeof(incog));
        incog.size = sizeof(incog);
        return p_cef_request_context_create_context(&incog, NULL);
    }

    mtx_lock(&g_mu);
    ctx_cache_entry_t* e = (ctx_cache_entry_t*)calloc(1, sizeof(ctx_cache_entry_t));
    if (e) {
        e->cache_path = dup_str(cache_path);
        e->ctx = ctx;
        cef_base_ref_counted_t* cb = (cef_base_ref_counted_t*)ctx;
        cb->add_ref(cb); /* cache holds one ref; caller receives one ref */
        e->next = g_ctx_cache;
        g_ctx_cache = e;
    }
    mtx_unlock(&g_mu);
    return ctx;
}

/* -------------------------------------------------------------------------
 * UI-thread embedded tab overlay operations
 * ---------------------------------------------------------------------- */
typedef struct create_tab_arg {
    char* tab_id;
    char* window_id;
    char* cache_path;
    char* initial_url;
    int x, y, w, h, visible;
} create_tab_arg_t;

static void remove_and_free_tab(const char* tab_id) {
    if (!tab_id || !*tab_id) return;
    tab_entry_t* removed = NULL;
    mtx_lock(&g_mu);
    tab_entry_t** pp = &g_tabs;
    while (*pp) {
        if (strcmp((*pp)->tab_id, tab_id) == 0) {
            removed = *pp;
            *pp = removed->next;
            break;
        }
        pp = &(*pp)->next;
    }
    mtx_unlock(&g_mu);
    if (removed) {
        if (removed->devtools_reg) cef_release(removed->devtools_reg);
        if (removed->overlay) cef_release(removed->overlay);
        if (removed->browser) cef_release(removed->browser);
        free_pending_cdp(removed);
        free(removed->tab_id);
        free(removed->window_id);
        free(removed->last_url);
        free(removed->last_title);
        free(removed);
    }
}

static void ui_create_embedded_tab(void* raw) {
    create_tab_arg_t* a = (create_tab_arg_t*)raw;
    if (!a) return;
    if (atomic_load(&g_shutting_down)) {
        remove_and_free_tab(a->tab_id);
        free(a->tab_id); free(a->window_id); free(a->cache_path); free(a->initial_url); free(a);
        return;
    }

    const char* target_win = (a->window_id && *a->window_id) ? a->window_id : "main";
    cef_window_t* win = retain_window(target_win);
    if (!win || win->is_closed(win)) {
        cef_release(win);
        ceflog("cefhost: target window %s not found for embedded tab %s", target_win, a->tab_id);
        remove_and_free_tab(a->tab_id);
        free(a->tab_id); free(a->window_id); free(a->cache_path); free(a->initial_url); free(a);
        return;
    }

    /* Block initial navigation to the shell RPC port even before the first frame exists. */
    const char* init_url = (a->initial_url && *a->initial_url) ? a->initial_url : "about:blank";
    if (cefhost_is_blocked_shell_url(init_url, g_cfg.shell_rpc_port)) {
        init_url = "about:blank";
    }

    cef_request_context_t* rctx = get_or_create_embedded_ctx(a->cache_path);
    apex_client_t* client = new_client(1, a->tab_id);
    int pref_w = a->w > 0 ? a->w : 1280;
    int pref_h = a->h > 0 ? a->h : 800;
    apex_bv_delegate_t* bvd = new_bv_delegate_sized(pref_w, pref_h);

    cef_string_t url_s;
    str_from_utf8(init_url, &url_s);
    cef_browser_settings_t bs;
    memset(&bs, 0, sizeof(bs));
    bs.size = sizeof(bs);
    bs.background_color = 0xFFFFFFFF;

    cef_browser_view_t* bv = p_cef_browser_view_create(
        &client->base, &url_s, &bs, NULL, rctx, &bvd->base);
    /* CEF consumes client's, bvd's, and rctx's refs on entry (Wrap/Unwrap semantics). */

    if (!bv && a->cache_path && *a->cache_path) {
        ceflog("cefhost: browser_view_create failed with profile %s for tab %s; retrying incognito",
               a->cache_path, a->tab_id);
        cef_request_context_t* incog_ctx = get_or_create_embedded_ctx("");
        apex_client_t* client2 = new_client(1, a->tab_id);
        apex_bv_delegate_t* bvd2 = new_bv_delegate_sized(pref_w, pref_h);
        bv = p_cef_browser_view_create(
            &client2->base, &url_s, &bs, NULL, incog_ctx, &bvd2->base);
    }
    str_clear(&url_s);

    if (!bv) {
        ceflog("cefhost: failed to create embedded browser_view for tab %s", a->tab_id);
        cef_release(win);
        remove_and_free_tab(a->tab_id);
        free(a->tab_id); free(a->window_id); free(a->cache_path); free(a->initial_url); free(a);
        return;
    }

    /* Wrap BrowserView inside a FillLayout CefPanel before attaching as an overlay so
     * CefOverlayViewHost hosts a plain container view rather than directly observing a
     * CefBrowserView. Never allow activation in background mode. */
    int bg = is_background_mode();
    int can_activate = bg ? 0 : 1;
    cef_overlay_controller_t* ov = NULL;
    cef_panel_t* holder = p_cef_panel_create ? p_cef_panel_create(NULL) : NULL;
    if (holder) {
        cef_fill_layout_t* fl = holder->set_to_fill_layout(holder);
        cef_release(fl);
        holder->add_child_view(holder, &bv->base); /* CEF consumes bv ref */
        ov = win->add_overlay_view(win, &holder->base, CEF_DOCKING_MODE_CUSTOM, can_activate);
    } else {
        ov = win->add_overlay_view(win, &bv->base, CEF_DOCKING_MODE_CUSTOM, can_activate);
    }

    if (ov) {
        if (a->w > 0 && a->h > 0) {
            cef_rect_t r = {a->x, a->y, a->w, a->h};
            ov->set_bounds(ov, &r);
            ov->set_visible(ov, (!bg && a->visible) ? 1 : 0);
        } else {
            ov->set_visible(ov, 0);
        }
        mtx_lock(&g_mu);
        tab_entry_t* t = find_tab_locked(a->tab_id);
        if (t && !t->closed) {
            if (t->overlay) {
                t->overlay->base.release((cef_base_ref_counted_t*)t->overlay);
            }
            t->overlay = ov;
            free(t->window_id);
            t->window_id = dup_str(target_win);
        } else {
            ov->destroy(ov);
            ov->base.release((cef_base_ref_counted_t*)ov);
        }
        mtx_unlock(&g_mu);
    } else {
        ceflog("cefhost: add_overlay_view returned NULL for tab %s", a->tab_id);
        remove_and_free_tab(a->tab_id);
    }

    cef_base_ref_counted_t* wb = (cef_base_ref_counted_t*)win;
    wb->release(wb);
    free(a->tab_id); free(a->window_id); free(a->cache_path); free(a->initial_url); free(a);
}

static void ui_sync_embedded_bounds(void* raw) {
    win_str_arg_t* a = (win_str_arg_t*)raw;
    cef_overlay_controller_t* ov = NULL;
    cef_browser_t* shell_br = NULL;
    mtx_lock(&g_mu);
    tab_entry_t* t = find_tab_locked(a->id);
    if (t && !t->closed && t->overlay) {
        ov = t->overlay;
        ov->base.add_ref((cef_base_ref_counted_t*)ov);
        const char* wid = (t->window_id && *t->window_id) ? t->window_id : "main";
        window_entry_t* w = find_window_locked(wid);
        if (w && w->browser) {
            shell_br = w->browser;
            shell_br->base.add_ref((cef_base_ref_counted_t*)shell_br);
        }
    }
    mtx_unlock(&g_mu);

    if (ov) {
        if (ov->is_valid(ov)) {
            int bg = is_background_mode();
            int want_visible = (!bg && a->flag && a->w > 0 && a->h > 0) ? 1 : 0;
            int was_visible = ov->is_visible(ov) ? 1 : 0;
            if (a->w > 0 && a->h > 0) {
                cef_rect_t r = {a->x, a->y, a->w, a->h};
                ov->set_bounds(ov, &r);
            }
            if (want_visible != was_visible) {
                ov->set_visible(ov, want_visible);
                /* Showing a can_activate overlay widget on macOS can steal keyboard focus
                 * from the shell WebView (e.g. BrowserPane's URL bar). Keep focus on the
                 * shell until the user explicitly clicks inside the embedded page. */
                if (want_visible && shell_br && !bg && cefhost_platform_app_is_active()) {
                    cef_browser_host_t* shost = shell_br->get_host(shell_br);
                    if (shost) {
                        shost->set_focus(shost, 1);
                        shost->base.release((cef_base_ref_counted_t*)shost);
                    }
                }
            }
        }
        ov->base.release((cef_base_ref_counted_t*)ov);
    }
    if (shell_br) {
        shell_br->base.release((cef_base_ref_counted_t*)shell_br);
    }
    free_win_str_arg(a);
}

static void ui_close_embedded_tab(void* raw) {
    win_str_arg_t* a = (win_str_arg_t*)raw;
    cef_overlay_controller_t* ov = NULL;
    cef_browser_t* br = NULL;

    mtx_lock(&g_mu);
    tab_entry_t* t = find_tab_locked(a->id);
    if (t) {
        t->closed = 1;
        br = t->browser;
        if (br) {
            br->base.add_ref((cef_base_ref_counted_t*)br);
            /* Hide overlay immediately; apex_ls_do_close / on_before_close tears it down
             * cleanly once close_browser finishes without racing widget destruction. */
            if (t->overlay) {
                ov = t->overlay;
                ov->base.add_ref((cef_base_ref_counted_t*)ov);
            }
        } else {
            /* Browser never finished creating; destroy overlay now. */
            ov = t->overlay;
            t->overlay = NULL;
        }
    }
    mtx_unlock(&g_mu);

    if (br) {
        if (ov) {
            if (ov->is_valid(ov)) ov->set_visible(ov, 0);
            ov->base.release((cef_base_ref_counted_t*)ov);
        }
        cef_browser_host_t* host = br->get_host(br);
        if (host) {
            host->close_browser(host, 1);
            host->base.release((cef_base_ref_counted_t*)host);
        }
        br->base.release((cef_base_ref_counted_t*)br);
    } else if (ov) {
        if (ov->is_valid(ov)) {
            ov->destroy(ov);
        }
        ov->base.release((cef_base_ref_counted_t*)ov);
    }
    free_win_str_arg(a);
}

static void ui_focus_embedded_tab(void* raw) {
    win_str_arg_t* a = (win_str_arg_t*)raw;
    if (is_background_mode()) {
        free_win_str_arg(a);
        return;
    }
    cef_overlay_controller_t* ov = NULL;
    cef_browser_t* br = NULL;

    mtx_lock(&g_mu);
    tab_entry_t* t = find_tab_locked(a->id);
    if (t && !t->closed) {
        if (t->overlay) {
            ov = t->overlay;
            ov->base.add_ref((cef_base_ref_counted_t*)ov);
        }
        if (t->browser) {
            br = t->browser;
            br->base.add_ref((cef_base_ref_counted_t*)br);
        }
    }
    mtx_unlock(&g_mu);

    if (ov) {
        if (ov->is_valid(ov)) ov->set_visible(ov, 1);
        ov->base.release((cef_base_ref_counted_t*)ov);
    }
    /* Only grant keyboard focus when ApexCode is already the active app so agent actions
     * never steal OS focus from the user. */
    if (br) {
        if (cefhost_platform_app_is_active()) {
            cef_browser_host_t* host = br->get_host(br);
            if (host) {
                host->set_focus(host, 1);
                host->base.release((cef_base_ref_counted_t*)host);
            }
        }
        br->base.release((cef_base_ref_counted_t*)br);
    }
    free_win_str_arg(a);
}

static void ui_toggle_devtools(void* raw) {
    win_str_arg_t* a = (win_str_arg_t*)raw;
    if (is_background_mode()) {
        free_win_str_arg(a);
        return;
    }
    cef_browser_t* br = NULL;

    mtx_lock(&g_mu);
    tab_entry_t* t = find_tab_locked(a->id);
    if (t && !t->closed && t->browser) {
        br = t->browser;
        br->base.add_ref((cef_base_ref_counted_t*)br);
    }
    mtx_unlock(&g_mu);

    if (br) {
        cef_browser_host_t* host = br->get_host(br);
        if (host) {
            if (host->has_dev_tools(host)) {
                host->close_dev_tools(host);
            } else {
                cef_window_info_t wi;
                memset(&wi, 0, sizeof(wi));
                wi.size = sizeof(wi);
#if defined(_WIN32)
                wi.style = WS_OVERLAPPEDWINDOW | WS_CLIPCHILDREN | WS_CLIPSIBLINGS | WS_VISIBLE;
                wi.bounds.x = CW_USEDEFAULT;
                wi.bounds.y = CW_USEDEFAULT;
                wi.bounds.width = CW_USEDEFAULT;
                wi.bounds.height = CW_USEDEFAULT;
                str_from_utf8("DevTools", &wi.window_name);
#endif
                cef_browser_settings_t bs;
                memset(&bs, 0, sizeof(bs));
                bs.size = sizeof(bs);
                host->show_dev_tools(host, &wi, NULL, &bs, NULL);
#if defined(_WIN32)
                str_clear(&wi.window_name);
#endif
            }
            host->base.release((cef_base_ref_counted_t*)host);
        }
        br->base.release((cef_base_ref_counted_t*)br);
    }
    free_win_str_arg(a);
}

typedef struct cdp_send_arg {
    char* tab_id;
    void* data;
    size_t len;
} cdp_send_arg_t;

static void ui_send_cdp(void* raw) {
    cdp_send_arg_t* a = (cdp_send_arg_t*)raw;
    cef_browser_t* br = NULL;
    int queued = 0;

    mtx_lock(&g_mu);
    tab_entry_t* t = find_tab_locked(a->tab_id);
    if (t && !t->closed) {
        if (t->browser) {
            br = t->browser;
            br->base.add_ref((cef_base_ref_counted_t*)br);
        } else {
            /* Browser not yet created; queue so on_after_created flushes in order. */
            pending_cdp_msg_t* m = (pending_cdp_msg_t*)calloc(1, sizeof(pending_cdp_msg_t));
            if (m) {
                m->data = a->data;
                m->len = a->len;
                a->data = NULL;
                if (t->pending_tail) t->pending_tail->next = m;
                else t->pending_head = m;
                t->pending_tail = m;
                queued = 1;
            }
        }
    }
    mtx_unlock(&g_mu);

    (void)queued;
    if (br) {
        cef_browser_host_t* host = br->get_host(br);
        if (host) {
            host->send_dev_tools_message(host, a->data, a->len);
            host->base.release((cef_base_ref_counted_t*)host);
        }
        br->base.release((cef_base_ref_counted_t*)br);
    }
    free(a->tab_id);
    free(a->data);
    free(a);
}

/* -------------------------------------------------------------------------
 * Graceful shutdown choreography
 * ---------------------------------------------------------------------- */
static int g_quit_attempts = 0;

static void ui_wait_and_quit(void* arg) {
    (void)arg;
    int open = atomic_load(&g_open_browsers);
    if (open <= 0 || g_quit_attempts >= 15) {
        /* Release cached request contexts prior to cef_shutdown(). */
        mtx_lock(&g_mu);
        ctx_cache_entry_t* c = g_ctx_cache;
        g_ctx_cache = NULL;
        mtx_unlock(&g_mu);
        while (c) {
            ctx_cache_entry_t* next = c->next;
            if (c->ctx) {
                cef_base_ref_counted_t* cb = (cef_base_ref_counted_t*)c->ctx;
                cb->release(cb);
            }
            free(c->cache_path);
            free(c);
            c = next;
        }
        p_cef_quit_message_loop();
        return;
    }
    g_quit_attempts++;
    post_ui_delayed_task(ui_wait_and_quit, NULL, 20);
}

static void ui_begin_shutdown(void* arg) {
    (void)arg;
    /* Snapshot all embedded tab overlays & browsers and all shell windows under g_mu. */
    mtx_lock(&g_mu);
    int tab_cap = 0;
    for (tab_entry_t* t = g_tabs; t; t = t->next) tab_cap++;
    cef_overlay_controller_t** ovs = tab_cap > 0
        ? (cef_overlay_controller_t**)calloc((size_t)tab_cap, sizeof(cef_overlay_controller_t*))
        : NULL;
    cef_browser_t** tab_brs = tab_cap > 0
        ? (cef_browser_t**)calloc((size_t)tab_cap, sizeof(cef_browser_t*))
        : NULL;
    int ov_count = 0;
    int br_count = 0;
    for (tab_entry_t* t = g_tabs; t; t = t->next) {
        t->closed = 1;
        if (ovs && t->overlay) {
            ovs[ov_count++] = t->overlay;
            t->overlay = NULL;
        }
        if (tab_brs && t->browser) {
            t->browser->base.add_ref((cef_base_ref_counted_t*)t->browser);
            tab_brs[br_count++] = t->browser;
        }
    }

    int cap = 0;
    for (window_entry_t* w = g_windows; w; w = w->next) cap++;
    cef_window_t** wins = cap > 0 ? (cef_window_t**)calloc((size_t)cap, sizeof(cef_window_t*)) : NULL;
    int count = 0;
    if (wins) {
        for (window_entry_t* w = g_windows; w; w = w->next) {
            if (w->window) {
                cef_base_ref_counted_t* wb = (cef_base_ref_counted_t*)w->window;
                wb->add_ref(wb);
                wins[count++] = w->window;
            }
        }
    }
    mtx_unlock(&g_mu);

    for (int i = 0; i < ov_count; i++) {
        if (ovs[i]->is_valid(ovs[i])) ovs[i]->destroy(ovs[i]);
        ovs[i]->base.release((cef_base_ref_counted_t*)ovs[i]);
    }
    free(ovs);
    for (int i = 0; i < br_count; i++) {
        cef_browser_host_t* host = tab_brs[i]->get_host(tab_brs[i]);
        if (host) {
            host->close_browser(host, 1);
            host->base.release((cef_base_ref_counted_t*)host);
        }
        tab_brs[i]->base.release((cef_base_ref_counted_t*)tab_brs[i]);
    }
    free(tab_brs);

    for (int i = 0; i < count; i++) {
        if (!wins[i]->is_closed(wins[i])) {
            wins[i]->close(wins[i]);
        }
        cef_base_ref_counted_t* wb = (cef_base_ref_counted_t*)wins[i];
        wb->release(wb);
    }
    free(wins);

    g_quit_attempts = 0;
    ui_wait_and_quit(NULL);
}

/* -------------------------------------------------------------------------
 * CefApp & CefBrowserProcessHandler
 * ---------------------------------------------------------------------- */
typedef struct apex_bph {
    cef_browser_process_handler_t base;
    cefhost_atomic_t ref_count;
} apex_bph_t;

DEFINE_REFCOUNT_METHODS(apex_bph, apex_bph_t, ref_count)
static int CEF_CALLBACK apex_bph_release(cef_base_ref_counted_t* self) {
    apex_bph_t* b = (apex_bph_t*)self;
    int r = atomic_sub(&b->ref_count, 1);
    if (r == 0) {
        free(b);
        return 1;
    }
    return 0;
}

static void CEF_CALLBACK apex_bph_on_context_initialized(cef_browser_process_handler_t* self) {
    (void)self;
    open_win_arg_t* a = (open_win_arg_t*)calloc(1, sizeof(open_win_arg_t));
    if (a) {
        a->id = dup_str("main");
        a->title = dup_str(g_main_title ? g_main_title : "ApexCode");
        a->url = dup_str(g_main_url ? g_main_url : "about:blank");
        a->x = g_cfg.main_x;
        a->y = g_cfg.main_y;
        a->width = g_cfg.main_width > 0 ? g_cfg.main_width : 1280;
        a->height = g_cfg.main_height > 0 ? g_cfg.main_height : 800;
        a->min_w = g_cfg.main_min_width > 0 ? g_cfg.main_min_width : 640;
        a->min_h = g_cfg.main_min_height > 0 ? g_cfg.main_min_height : 400;
        a->has_pos = g_cfg.main_has_pos;
        ui_open_window(a);
    }
    goCEFOnStarted();
}

typedef struct apex_app {
    cef_app_t base;
    cefhost_atomic_t ref_count;
    apex_bph_t* bph;
} apex_app_t;

DEFINE_REFCOUNT_METHODS(apex_app, apex_app_t, ref_count)
static int CEF_CALLBACK apex_app_release(cef_base_ref_counted_t* self) {
    apex_app_t* a = (apex_app_t*)self;
    int r = atomic_sub(&a->ref_count, 1);
    if (r == 0) {
        if (a->bph) apex_bph_release((cef_base_ref_counted_t*)a->bph);
        free(a);
        return 1;
    }
    return 0;
}

static void CEF_CALLBACK apex_app_on_before_command_line_processing(
    cef_app_t* self,
    const cef_string_t* process_type,
    cef_command_line_t* command_line) {
    (void)self;
    (void)process_type;
    if (!command_line) return;
    /* Never trigger macOS Keychain prompts or background phone-home traffic. */
    cef_string_t sw1, sw2, val2, sw3;
    str_from_utf8("use-mock-keychain", &sw1);
    command_line->append_switch(command_line, &sw1);
    str_clear(&sw1);

    str_from_utf8("password-store", &sw2);
    str_from_utf8("basic", &val2);
    command_line->append_switch_with_value(command_line, &sw2, &val2);
    str_clear(&sw2);
    str_clear(&val2);

    str_from_utf8("disable-background-networking", &sw3);
    command_line->append_switch(command_line, &sw3);
    str_clear(&sw3);
    cef_release(command_line);
}

static cef_browser_process_handler_t* CEF_CALLBACK apex_app_get_bph(cef_app_t* self) {
    apex_app_t* a = (apex_app_t*)self;
    if (!a->bph) return NULL;
    apex_bph_add_ref((cef_base_ref_counted_t*)a->bph);
    return &a->bph->base;
}

static apex_app_t* new_apex_app(void) {
    apex_app_t* a = (apex_app_t*)calloc(1, sizeof(apex_app_t));
    apex_bph_t* b = (apex_bph_t*)calloc(1, sizeof(apex_bph_t));
    if (!a || !b) {
        free(a);
        free(b);
        return NULL;
    }
    INIT_BASE_REF(b, cef_browser_process_handler_t, apex_bph, ref_count);
    b->base.on_context_initialized = apex_bph_on_context_initialized;

    INIT_BASE_REF(a, cef_app_t, apex_app, ref_count);
    a->bph = b;
    a->base.on_before_command_line_processing = apex_app_on_before_command_line_processing;
    a->base.get_browser_process_handler = apex_app_get_bph;
    return a;
}

#if defined(_WIN32)
static int win_file_exists_w(const wchar_t* path) {
    if (!path || !*path) return 0;
    DWORD attr = GetFileAttributesW(path);
    return (attr != INVALID_FILE_ATTRIBUTES && !(attr & FILE_ATTRIBUTE_DIRECTORY)) ? 1 : 0;
}

static int win_dir_exists_w(const wchar_t* path) {
    if (!path || !*path) return 0;
    DWORD attr = GetFileAttributesW(path);
    return (attr != INVALID_FILE_ATTRIBUTES && (attr & FILE_ATTRIBUTE_DIRECTORY)) ? 1 : 0;
}

static int win_module_dir_w(HMODULE mod, wchar_t* out, size_t out_cap) {
    if (!out || out_cap == 0) return 0;
    DWORD len = GetModuleFileNameW(mod, out, (DWORD)out_cap);
    if (len == 0 || len >= (DWORD)out_cap) {
        out[0] = L'\0';
        return 0;
    }
    wchar_t* sep = wcsrchr(out, L'\\');
    wchar_t* fsep = wcsrchr(out, L'/');
    if (fsep && (!sep || fsep > sep)) sep = fsep;
    if (!sep) {
        out[0] = L'\0';
        return 0;
    }
    *sep = L'\0';
    return 1;
}

static int win_wstr_to_utf8(const wchar_t* src, char* dst, size_t dst_cap) {
    if (!src || !dst || dst_cap == 0) return 0;
    int n = WideCharToMultiByte(CP_UTF8, 0, src, -1, dst, (int)dst_cap, NULL, NULL);
    if (n <= 0) {
        dst[0] = '\0';
        return 0;
    }
    return 1;
}

static int win_resolve_full_w(const wchar_t* rel, wchar_t* out, size_t out_cap) {
    DWORD n = GetFullPathNameW(rel, (DWORD)out_cap, out, NULL);
    return (n > 0 && n < (DWORD)out_cap) ? 1 : 0;
}

static int win_find_helper_utf8(char* out, size_t out_cap) {
    wchar_t exe_dir[MAX_PATH * 4];
    wchar_t cand[MAX_PATH * 4];
    wchar_t full[MAX_PATH * 4];
    if (win_module_dir_w(NULL, exe_dir, sizeof(exe_dir) / sizeof(exe_dir[0]))) {
        _snwprintf(cand, sizeof(cand) / sizeof(cand[0]) - 1, L"%ls\\apexcode-helper.exe", exe_dir);
        cand[sizeof(cand) / sizeof(cand[0]) - 1] = L'\0';
        if (win_file_exists_w(cand) && win_resolve_full_w(cand, full, sizeof(full) / sizeof(full[0]))) {
            return win_wstr_to_utf8(full, out, out_cap);
        }
        _snwprintf(cand, sizeof(cand) / sizeof(cand[0]) - 1, L"%ls\\..\\bin\\apexcode-helper.exe", exe_dir);
        cand[sizeof(cand) / sizeof(cand[0]) - 1] = L'\0';
        if (win_resolve_full_w(cand, full, sizeof(full) / sizeof(full[0])) && win_file_exists_w(full)) {
            return win_wstr_to_utf8(full, out, out_cap);
        }
    }
    wchar_t env_hp[MAX_PATH * 4];
    DWORD elen = GetEnvironmentVariableW(L"APEXCODE_HELPER_PATH", env_hp, (DWORD)(sizeof(env_hp) / sizeof(env_hp[0])));
    if (elen > 0 && elen < sizeof(env_hp) / sizeof(env_hp[0])) {
        if (win_resolve_full_w(env_hp, full, sizeof(full) / sizeof(full[0])) && win_file_exists_w(full)) {
            return win_wstr_to_utf8(full, out, out_cap);
        }
    }
    return 0;
}

static int win_find_resources_dir_utf8(char* res_out, size_t res_cap, char* loc_out, size_t loc_cap) {
    res_out[0] = '\0';
    loc_out[0] = '\0';

    wchar_t exe_dir[MAX_PATH * 4];
    wchar_t check[MAX_PATH * 4];
    /* Packaged layout: resources.pak sits next to ApexCode.exe; CEF default lookup works directly. */
    if (win_module_dir_w(NULL, exe_dir, sizeof(exe_dir) / sizeof(exe_dir[0]))) {
        _snwprintf(check, sizeof(check) / sizeof(check[0]) - 1, L"%ls\\resources.pak", exe_dir);
        check[sizeof(check) / sizeof(check[0]) - 1] = L'\0';
        if (win_file_exists_w(check)) {
            return 0;
        }
    }

    /* Dev / SDK layout: locate Resources relative to loaded libcef.dll or APEXCODE_CEF_DIR. */
    wchar_t candidates[3][MAX_PATH * 4];
    int ncand = 0;
    wchar_t cef_dir[MAX_PATH * 4];
    if (g_cef_lib && win_module_dir_w((HMODULE)g_cef_lib, cef_dir, sizeof(cef_dir) / sizeof(cef_dir[0]))) {
        _snwprintf(candidates[ncand], MAX_PATH * 4 - 1, L"%ls", cef_dir);
        candidates[ncand][MAX_PATH * 4 - 1] = L'\0';
        ncand++;
        _snwprintf(candidates[ncand], MAX_PATH * 4 - 1, L"%ls\\..\\Resources", cef_dir);
        candidates[ncand][MAX_PATH * 4 - 1] = L'\0';
        ncand++;
    }
    wchar_t env_dir[MAX_PATH * 4];
    DWORD elen = GetEnvironmentVariableW(L"APEXCODE_CEF_DIR", env_dir, (DWORD)(sizeof(env_dir) / sizeof(env_dir[0])));
    if (elen > 0 && elen < sizeof(env_dir) / sizeof(env_dir[0])) {
        _snwprintf(candidates[ncand], MAX_PATH * 4 - 1, L"%ls\\Resources", env_dir);
        candidates[ncand][MAX_PATH * 4 - 1] = L'\0';
        ncand++;
    }

    for (int i = 0; i < ncand; i++) {
        wchar_t full_dir[MAX_PATH * 4];
        if (!win_resolve_full_w(candidates[i], full_dir, sizeof(full_dir) / sizeof(full_dir[0]))) {
            continue;
        }
        _snwprintf(check, sizeof(check) / sizeof(check[0]) - 1, L"%ls\\resources.pak", full_dir);
        check[sizeof(check) / sizeof(check[0]) - 1] = L'\0';
        if (win_file_exists_w(check)) {
            if (win_wstr_to_utf8(full_dir, res_out, res_cap)) {
                wchar_t loc_dir[MAX_PATH * 4];
                _snwprintf(loc_dir, sizeof(loc_dir) / sizeof(loc_dir[0]) - 1, L"%ls\\locales", full_dir);
                loc_dir[sizeof(loc_dir) / sizeof(loc_dir[0]) - 1] = L'\0';
                if (win_dir_exists_w(loc_dir)) {
                    win_wstr_to_utf8(loc_dir, loc_out, loc_cap);
                }
                return 1;
            }
        }
    }
    return 0;
}
#endif

/* -------------------------------------------------------------------------
 * Public C entry points
 * ---------------------------------------------------------------------- */
CEFHOST_API int cefhost_run(const cefhost_config_t* cfg) {
    if (!cfg) return -1;
    ensure_mu();
    atomic_store(&g_shutting_down, 0);

    g_cfg = *cfg;
    free(g_app_name); g_app_name = dup_str(cfg->app_name);
    free(g_root_cache_path); g_root_cache_path = dup_str(cfg->root_cache_path);
    free(g_main_url); g_main_url = dup_str(cfg->main_url);
    free(g_main_title); g_main_title = dup_str(cfg->main_title);

    char err_buf[512];
    char resolved_fw[PATH_MAX];
    char resolved_bundle[PATH_MAX];
    g_cef_lib = cefhost_platform_load_lib(
        cfg->cef_framework_path, err_buf, sizeof(err_buf),
        resolved_fw, sizeof(resolved_fw),
        resolved_bundle, sizeof(resolved_bundle));
    if (!g_cef_lib) {
        ceflog("cefhost: failed to load CEF library: %s", err_buf);
        return -1;
    }
    if (resolve_all_symbols() != 0) {
        return -1;
    }

    /* MANDATORY FIRST CALL immediately after dlopen and BEFORE cef_execute_process / cef_initialize. */
    const char* hash = p_cef_api_hash(CEF_API_VERSION, 0);
    if (!hash) {
        ceflog("cefhost: cef_api_hash returned NULL (version mismatch?)");
        return -1;
    }

    cef_main_args_t main_args;
    memset(&main_args, 0, sizeof(main_args));
#if !defined(_WIN32)
    /* Inject Keychain-bypass and background-networking flags directly into argv so all
     * child helper processes (NetworkService, StorageService, Renderer) inherit them. */
    const char* extra_flags[] = {
        "--use-mock-keychain",
        "--password-store=basic",
        "--disable-background-networking",
    };
    int extra_count = (int)(sizeof(extra_flags) / sizeof(extra_flags[0]));
    int base_argc = (cfg->argc > 0 && cfg->argv) ? cfg->argc : 0;
    int patched_argc = 0;
    char** patched_argv = (char**)calloc((size_t)(base_argc + extra_count + 1), sizeof(char*));
    if (patched_argv) {
        for (int i = 0; i < base_argc; i++) {
            patched_argv[patched_argc++] = dup_str(cfg->argv[i]);
        }
        if (patched_argc == 0) {
            patched_argv[patched_argc++] = dup_str("apexcode");
        }
        for (int e = 0; e < extra_count; e++) {
            int found = 0;
            size_t key_len = strlen(extra_flags[e]);
            for (int i = 1; i < base_argc; i++) {
                if (cfg->argv[i] && strncmp(cfg->argv[i], extra_flags[e], key_len) == 0) {
                    found = 1;
                    break;
                }
            }
            if (!found) {
                patched_argv[patched_argc++] = dup_str(extra_flags[e]);
            }
        }
        patched_argv[patched_argc] = NULL;
        main_args.argc = patched_argc;
        main_args.argv = patched_argv;
    } else {
        main_args.argc = cfg->argc;
        main_args.argv = cfg->argv;
    }
#else
    main_args.instance = GetModuleHandle(NULL);
#endif

    apex_app_t* app = new_apex_app();
    if (!app) return -1;

    /* Run secondary process check (returns -1 in browser process).
     * CEF C API consumes 1 ref per client-allocated pointer passed in. */
    apex_app_add_ref((cef_base_ref_counted_t*)app);
    int exit_code = p_cef_execute_process(&main_args, &app->base, NULL);
    if (exit_code >= 0) {
        apex_app_release((cef_base_ref_counted_t*)app);
#if !defined(_WIN32)
        if (patched_argv) {
            for (int i = 0; i < patched_argc; i++) free(patched_argv[i]);
            free(patched_argv);
        }
#endif
        return exit_code;
    }

    /* Initialize platform NSApplication (CefAppProtocol) + native menu BEFORE cef_initialize. */
    cefhost_platform_init_app(g_app_name);

    cef_settings_t settings;
    memset(&settings, 0, sizeof(settings));
    settings.size = sizeof(settings);
    settings.no_sandbox = 1;               /* required for ad-hoc signed local macOS builds */
    settings.remote_debugging_port = 0;    /* SECURITY: NEVER expose a remote debugging port! */
    settings.background_color = cfg->background_color ? cfg->background_color : 0xFF0D0E10;
    settings.log_severity = LOGSEVERITY_WARNING;
    settings.multi_threaded_message_loop = 0;
    settings.external_message_pump = 0;

    if (g_root_cache_path && *g_root_cache_path) {
        str_from_utf8(g_root_cache_path, &settings.root_cache_path);
    }
    const char* fw_dir = (cfg->framework_dir_path && *cfg->framework_dir_path)
        ? cfg->framework_dir_path : resolved_fw;
    if (fw_dir && *fw_dir) {
        str_from_utf8(fw_dir, &settings.framework_dir_path);
    }
    const char* bundle_dir = (cfg->main_bundle_path && *cfg->main_bundle_path)
        ? cfg->main_bundle_path : resolved_bundle;
    if (bundle_dir && *bundle_dir) {
        str_from_utf8(bundle_dir, &settings.main_bundle_path);
    }
    if (cfg->subprocess_path && *cfg->subprocess_path) {
        str_from_utf8(cfg->subprocess_path, &settings.browser_subprocess_path);
    }
#if defined(__APPLE__)
    else if (bundle_dir && *bundle_dir && g_app_name && *g_app_name) {
        char hp[PATH_MAX];
        snprintf(hp, sizeof(hp), "%s/Contents/Frameworks/%s Helper.app/Contents/MacOS/%s Helper",
                 bundle_dir, g_app_name, g_app_name);
        FILE* f = fopen(hp, "rb");
        if (f) {
            fclose(f);
            str_from_utf8(hp, &settings.browser_subprocess_path);
        }
    }
#elif defined(_WIN32)
    else {
        char hp[PATH_MAX];
        if (win_find_helper_utf8(hp, sizeof(hp))) {
            str_from_utf8(hp, &settings.browser_subprocess_path);
        } else {
            ceflog("cefhost: warning: apexcode-helper.exe not found next to exe or in ../bin");
        }
    }

    char res_dir[PATH_MAX];
    char loc_dir[PATH_MAX];
    if (win_find_resources_dir_utf8(res_dir, sizeof(res_dir), loc_dir, sizeof(loc_dir))) {
        if (res_dir[0]) {
            str_from_utf8(res_dir, &settings.resources_dir_path);
        }
        if (loc_dir[0]) {
            str_from_utf8(loc_dir, &settings.locales_dir_path);
        }
    }

    if (g_root_cache_path && *g_root_cache_path) {
        char log_path[PATH_MAX];
        snprintf(log_path, sizeof(log_path), "%s\\cef-debug.log", g_root_cache_path);
        str_from_utf8(log_path, &settings.log_file);
    }

    if (FindResourceW(GetModuleHandleW(NULL), MAKEINTRESOURCEW(101), MAKEINTRESOURCEW(14) /* RT_GROUP_ICON */) != NULL) {
        settings.chrome_app_icon_id = 101;
    }
#endif

    apex_app_add_ref((cef_base_ref_counted_t*)app);
    int init_ok = p_cef_initialize(&main_args, &settings, &app->base, NULL);

    str_clear(&settings.root_cache_path);
    str_clear(&settings.framework_dir_path);
    str_clear(&settings.main_bundle_path);
    str_clear(&settings.browser_subprocess_path);
    str_clear(&settings.resources_dir_path);
    str_clear(&settings.locales_dir_path);
    str_clear(&settings.log_file);

    if (!init_ok) {
        ceflog("cefhost: cef_initialize failed");
        apex_app_release((cef_base_ref_counted_t*)app);
#if !defined(_WIN32)
        if (patched_argv) {
            for (int i = 0; i < patched_argc; i++) free(patched_argv[i]);
            free(patched_argv);
        }
#endif
        return -1;
    }

    atomic_store(&g_initialized, 1);
    p_cef_run_message_loop();
    atomic_store(&g_initialized, 0);

    p_cef_shutdown();
    apex_app_release((cef_base_ref_counted_t*)app);
#if !defined(_WIN32)
    if (patched_argv) {
        for (int i = 0; i < patched_argc; i++) free(patched_argv[i]);
        free(patched_argv);
    }
#endif
    return 0;
}

CEFHOST_API void cefhost_quit(void) {
    if (!atomic_load(&g_initialized)) return;
    if (atomic_xchg(&g_shutting_down, 1)) return;
    if (p_cef_currently_on && p_cef_currently_on(TID_UI)) {
        ui_begin_shutdown(NULL);
    } else if (p_cef_post_task) {
        apex_task_t* t = (apex_task_t*)calloc(1, sizeof(apex_task_t));
        if (t) {
            INIT_BASE_REF(t, cef_task_t, apex_task, ref_count);
            t->base.execute = apex_task_execute;
            t->fn = ui_begin_shutdown;
            p_cef_post_task(TID_UI, &t->base);
            /* CEF takes ownership of t's initial ref. */
        }
    }
}

CEFHOST_API int cefhost_open_window(const char* id, const char* title, const char* url,
                                    int x, int y, int width, int height, int min_w, int min_h, int has_pos) {
    if (!atomic_load(&g_initialized)) return -1;
    open_win_arg_t* a = (open_win_arg_t*)calloc(1, sizeof(open_win_arg_t));
    if (!a) return -1;
    a->id = dup_str(id);
    a->title = dup_str(title);
    a->url = dup_str(url);
    a->x = x; a->y = y; a->width = width; a->height = height;
    a->min_w = min_w; a->min_h = min_h; a->has_pos = has_pos;
    if (post_ui_task(ui_open_window, a) != 0) {
        free(a->id); free(a->title); free(a->url); free(a);
        return -1;
    }
    return 0;
}

static int dispatch_win_str(task_fn_t fn, const char* id, const char* val,
                            int x, int y, int w, int h, int flag, double dval) {
    if (!atomic_load(&g_initialized)) return -1;
    win_str_arg_t* a = (win_str_arg_t*)calloc(1, sizeof(win_str_arg_t));
    if (!a) return -1;
    a->id = dup_str(id);
    a->val = dup_str(val);
    a->x = x; a->y = y; a->w = w; a->h = h; a->flag = flag; a->dval = dval;
    if (post_ui_task(fn, a) != 0) {
        free_win_str_arg(a);
        return -1;
    }
    return 0;
}

CEFHOST_API int cefhost_close_window(const char* id) {
    return dispatch_win_str(ui_close_window, id, NULL, 0, 0, 0, 0, 0, 0.0);
}

CEFHOST_API int cefhost_focus_window(const char* id) {
    return dispatch_win_str(ui_focus_window, id, NULL, 0, 0, 0, 0, 0, 0.0);
}

CEFHOST_API int cefhost_set_window_title(const char* id, const char* title) {
    return dispatch_win_str(ui_set_title, id, title, 0, 0, 0, 0, 0, 0.0);
}

CEFHOST_API int cefhost_minimize_window(const char* id) {
    return dispatch_win_str(ui_minimize, id, NULL, 0, 0, 0, 0, 0, 0.0);
}

CEFHOST_API int cefhost_toggle_maximize_window(const char* id) {
    return dispatch_win_str(ui_toggle_maximize, id, NULL, 0, 0, 0, 0, 0, 0.0);
}

CEFHOST_API int cefhost_set_window_bounds(const char* id, int x, int y, int width, int height, int has_pos) {
    return dispatch_win_str(ui_set_bounds, id, NULL, x, y, width, height, has_pos, 0.0);
}

CEFHOST_API void cefhost_set_all_zoom(double zoom_level) {
    (void)dispatch_win_str(ui_set_all_zoom, NULL, NULL, 0, 0, 0, 0, 0, zoom_level);
}

CEFHOST_API void cefhost_set_all_zoom_ptr(const double* zoom_level) {
    if (!zoom_level) return;
    cefhost_set_all_zoom(*zoom_level);
}

CEFHOST_API int cefhost_exec_js(const char* window_id, const char* script) {
    if (!script) return -1;
    return dispatch_win_str(ui_exec_js, (window_id && *window_id) ? window_id : "main",
                            script, 0, 0, 0, 0, 0, 0.0);
}

CEFHOST_API int cefhost_get_displays(cefhost_display_t* out, int max_count) {
    if (!atomic_load(&g_initialized) ||
        atomic_load(&g_shutting_down) ||
        !out || max_count <= 0) {
        return 0;
    }
    if (!p_cef_currently_on || !p_cef_display_get_count ||
        !p_cef_display_get_primary || !p_cef_display_get_alls) {
        return 0;
    }
    get_displays_arg_t* arg = (get_displays_arg_t*)calloc(1, sizeof(get_displays_arg_t));
    if (!arg) return 0;
    arg->ref_count = 2; /* caller + UI task */
    arg->max_count = max_count < CEFHOST_MAX_DISPLAYS ? max_count : CEFHOST_MAX_DISPLAYS;
    mtx_init(&arg->mu);
    cnd_init(&arg->cond);

    if (p_cef_currently_on(TID_UI)) {
        ui_get_displays(arg);
        int n = arg->count;
        if (n > 0) memcpy(out, arg->results, (size_t)n * sizeof(cefhost_display_t));
        get_displays_arg_release(arg);
        return n;
    }
    if (post_ui_task(ui_get_displays, arg) != 0) {
        /* UI task won't run; drop both refs. */
        get_displays_arg_release(arg);
        get_displays_arg_release(arg);
        return 0;
    }
    mtx_lock(&arg->mu);
    if (!arg->done) {
        (void)cnd_wait_ms(&arg->cond, &arg->mu, 1000);
    }
    int n = arg->done ? arg->count : 0;
    if (n > 0) {
        memcpy(out, arg->results, (size_t)n * sizeof(cefhost_display_t));
    }
    mtx_unlock(&arg->mu);
    get_displays_arg_release(arg);
    return n;
}

CEFHOST_API char* cefhost_pick_folder(const char* title) {
    return cefhost_platform_pick_folder(title);
}

CEFHOST_API void cefhost_free(void* ptr) {
    free(ptr);
}

CEFHOST_API int cefhost_create_embedded_tab(const char* tab_id, const char* window_id, const char* cache_path,
                                            const char* initial_url, int x, int y, int w, int h, int visible) {
    if (!atomic_load(&g_initialized) || !tab_id || !*tab_id) return -1;
    ensure_mu();

    /* Register tab_entry synchronously so early SendDevToolsMessage / SyncEmbeddedBounds find it. */
    mtx_lock(&g_mu);
    tab_entry_t* existing = find_tab_locked(tab_id);
    if (!existing) {
        tab_entry_t* t = (tab_entry_t*)calloc(1, sizeof(tab_entry_t));
        if (!t) {
            mtx_unlock(&g_mu);
            return -1;
        }
        t->tab_id = dup_str(tab_id);
        t->window_id = dup_str((window_id && *window_id) ? window_id : "main");
        t->last_url = dup_str(initial_url ? initial_url : "");
        t->last_title = dup_str("");
        t->next = g_tabs;
        g_tabs = t;
    } else {
        existing->closed = 0;
    }
    mtx_unlock(&g_mu);

    create_tab_arg_t* a = (create_tab_arg_t*)calloc(1, sizeof(create_tab_arg_t));
    if (!a) return -1;
    a->tab_id = dup_str(tab_id);
    a->window_id = dup_str((window_id && *window_id) ? window_id : "main");
    a->cache_path = dup_str(cache_path);
    a->initial_url = dup_str(initial_url);
    a->x = x; a->y = y; a->w = w; a->h = h; a->visible = visible;
    if (post_ui_task(ui_create_embedded_tab, a) != 0) {
        remove_and_free_tab(tab_id);
        free(a->tab_id); free(a->window_id); free(a->cache_path); free(a->initial_url); free(a);
        return -1;
    }
    return 0;
}

CEFHOST_API int cefhost_sync_embedded_bounds(const char* tab_id, const char* window_id,
                                             int x, int y, int w, int h, int visible) {
    if (!tab_id || !*tab_id) return -1;
    return dispatch_win_str(ui_sync_embedded_bounds, tab_id, window_id, x, y, w, h, visible, 0.0);
}

CEFHOST_API int cefhost_close_embedded_tab(const char* tab_id) {
    if (!tab_id || !*tab_id) return -1;
    return dispatch_win_str(ui_close_embedded_tab, tab_id, NULL, 0, 0, 0, 0, 0, 0.0);
}

CEFHOST_API int cefhost_focus_embedded_tab(const char* tab_id) {
    if (!tab_id || !*tab_id) return -1;
    return dispatch_win_str(ui_focus_embedded_tab, tab_id, NULL, 0, 0, 0, 0, 0, 0.0);
}

CEFHOST_API int cefhost_toggle_devtools(const char* tab_id) {
    if (!tab_id || !*tab_id) return -1;
    return dispatch_win_str(ui_toggle_devtools, tab_id, NULL, 0, 0, 0, 0, 0, 0.0);
}

CEFHOST_API int cefhost_send_devtools_message(const char* tab_id, const void* json_bytes, size_t len) {
    if (!atomic_load(&g_initialized) || !tab_id || !*tab_id || !json_bytes || len == 0) {
        return -1;
    }
    cdp_send_arg_t* a = (cdp_send_arg_t*)calloc(1, sizeof(cdp_send_arg_t));
    if (!a) return -1;
    a->tab_id = dup_str(tab_id);
    a->data = malloc(len);
    if (!a->data) {
        free(a->tab_id);
        free(a);
        return -1;
    }
    memcpy(a->data, json_bytes, len);
    a->len = len;
    if (post_ui_task(ui_send_cdp, a) != 0) {
        free(a->tab_id);
        free(a->data);
        free(a);
        return -1;
    }
    return 0;
}
