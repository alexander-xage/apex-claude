#ifndef APEXCODE_CEFHOST_BRIDGE_H
#define APEXCODE_CEFHOST_BRIDGE_H

#include <stddef.h>
#include <stdint.h>

#ifdef __cplusplus
extern "C" {
#endif

typedef struct cefhost_config {
    const char* app_name;
    const char* cef_framework_path; /* optional explicit library path */
    const char* framework_dir_path; /* optional explicit framework dir (macOS) */
    const char* main_bundle_path;   /* optional explicit .app bundle root (macOS) */
    const char* subprocess_path;    /* optional explicit helper binary (Linux/Windows) */
    const char* root_cache_path;    /* required per-channel cache root */
    const char* main_url;           /* initial shell URL (loopback RPC server) */
    const char* main_title;
    int main_x;
    int main_y;
    int main_width;
    int main_height;
    int main_min_width;
    int main_min_height;
    int main_has_pos;
    int shell_rpc_port;             /* C-level block for embedded tabs accessing shell RPC */
    uint32_t background_color;      /* ARGB, e.g. 0xFF0D0E10 */
    int frameless;                  /* 1 for custom-titlebar / hidden-inset frameless windows */
    int argc;                       /* process argc (POSIX) */
    char** argv;                    /* process argv (POSIX) */
} cefhost_config_t;

typedef struct cefhost_display {
    int64_t id;
    int x;
    int y;
    int width;
    int height;
    int is_primary;
} cefhost_display_t;

/* Lifecycle (runs on the locked main OS thread). */
int cefhost_run(const cefhost_config_t* cfg);
void cefhost_quit(void);

/* Top-level shell windows (safe from any goroutine; dispatches to TID_UI). */
int cefhost_open_window(const char* id,
                        const char* title,
                        const char* url,
                        int x,
                        int y,
                        int width,
                        int height,
                        int min_w,
                        int min_h,
                        int has_pos);
int cefhost_close_window(const char* id);
int cefhost_focus_window(const char* id);
int cefhost_set_window_title(const char* id, const char* title);
int cefhost_minimize_window(const char* id);
int cefhost_toggle_maximize_window(const char* id);
int cefhost_set_window_bounds(const char* id, int x, int y, int width, int height, int has_pos);
int cefhost_get_displays(cefhost_display_t* out, int max_count);
void cefhost_set_all_zoom(double zoom_level);
int cefhost_exec_js(const char* window_id, const char* script);
char* cefhost_pick_folder(const char* title); /* caller frees with free() */

/* In-pane embedded Chromium browser overlays (safe from any goroutine; dispatches to TID_UI). */
int cefhost_create_embedded_tab(const char* tab_id,
                                const char* window_id,
                                const char* cache_path,
                                const char* initial_url,
                                int x,
                                int y,
                                int w,
                                int h,
                                int visible);
int cefhost_sync_embedded_bounds(const char* tab_id,
                                 const char* window_id,
                                 int x,
                                 int y,
                                 int w,
                                 int h,
                                 int visible);
int cefhost_close_embedded_tab(const char* tab_id);
int cefhost_focus_embedded_tab(const char* tab_id);
int cefhost_toggle_devtools(const char* tab_id);
int cefhost_send_devtools_message(const char* tab_id, const void* json_bytes, size_t len);

/* Platform abstraction implemented in platform_darwin.m / platform_linux.c / platform_windows.c. */
void* cefhost_platform_load_lib(const char* explicit_path,
                                char* err_buf,
                                size_t err_len,
                                char* resolved_fw_dir,
                                size_t fw_len,
                                char* resolved_bundle_dir,
                                size_t bundle_len);
void* cefhost_platform_get_sym(void* lib, const char* name);
void cefhost_platform_init_app(const char* app_name);
int cefhost_platform_app_is_active(void);
char* cefhost_platform_pick_folder(const char* title);

/* URL guard helper (exposed for unit tests too). */
int cefhost_is_blocked_shell_url(const char* url, int shell_rpc_port);

/* Go callbacks (implemented via //export in cef_runtime.go; non-const matches cgo's _cgo_export.h). */
extern void goCEFOnStarted(void);
extern void goCEFOnWindowClosing(char* window_id);
extern void goCEFOnWindowBoundsChanged(char* window_id, int x, int y, int w, int h, int64_t display_id);
extern void goCEFOnDevToolsMessage(char* tab_id, void* data, int len);
extern void goCEFOnNavigation(char* tab_id, char* url, char* title);
extern void goCEFOnTabClosed(char* tab_id);
extern int goCEFOnBeforeResourceLoad(char* tab_id, char* url, char* method, int is_nav);
extern void goCEFLog(char* msg);

#ifdef __cplusplus
}
#endif

#endif /* APEXCODE_CEFHOST_BRIDGE_H */
