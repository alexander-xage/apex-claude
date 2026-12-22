//go:build ignore

#if defined(_MSC_VER)
#ifndef _CRT_SECURE_NO_WARNINGS
#define _CRT_SECURE_NO_WARNINGS
#endif
#endif

#define COBJMACROS
#define WIN32_LEAN_AND_MEAN
#include <windows.h>
#include <dwmapi.h>
#include <objbase.h>
#include <shobjidl.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <wchar.h>

#include "bridge.h"

typedef BOOL(WINAPI* set_dpi_awareness_ctx_fn)(HANDLE);

static HICON g_icon_small = NULL;
static HICON g_icon_big = NULL;
static int g_icons_loaded = 0;

void cefhost_platform_init_app(const char* app_name) {
    (void)app_name;
    /* Enable Per-Monitor V2 DPI awareness dynamically so HiDPI scaling is crisp
     * even when launched without an embedded manifest (e.g. dev mode). */
    HMODULE user32 = GetModuleHandleA("user32.dll");
    if (user32) {
        set_dpi_awareness_ctx_fn fn =
            (set_dpi_awareness_ctx_fn)GetProcAddress(user32, "SetProcessDpiAwarenessContext");
        if (fn) {
            /* DPI_AWARENESS_CONTEXT_PER_MONITOR_AWARE_V2 == (DPI_AWARENESS_CONTEXT)-4 */
            (void)fn((HANDLE)(intptr_t)-4);
        }
    }
}

static void load_app_icons_once(void) {
    if (g_icons_loaded) return;
    g_icons_loaded = 1;

    int sm_x = GetSystemMetrics(SM_CXSMICON);
    int sm_y = GetSystemMetrics(SM_CYSMICON);
    int lg_x = GetSystemMetrics(SM_CXICON);
    int lg_y = GetSystemMetrics(SM_CYICON);

    HMODULE exe_mod = GetModuleHandleW(NULL);
    /* Try embedded icon resource ID 101 (apexcode.rc / IDR_MAINFRAME), then ID 1. */
    const WORD ids[2] = {101, 1};
    for (int i = 0; i < 2 && (!g_icon_small || !g_icon_big); i++) {
        if (!g_icon_small) {
            g_icon_small = (HICON)LoadImageW(exe_mod, MAKEINTRESOURCEW(ids[i]),
                                             IMAGE_ICON, sm_x, sm_y, LR_DEFAULTCOLOR);
        }
        if (!g_icon_big) {
            g_icon_big = (HICON)LoadImageW(exe_mod, MAKEINTRESOURCEW(ids[i]),
                                           IMAGE_ICON, lg_x, lg_y, LR_DEFAULTCOLOR);
        }
    }

    if (g_icon_small && g_icon_big) {
        return;
    }

    /* Fallback for dev builds without embedded .syso resources: load icon.ico next to exe. */
    wchar_t exe_path[MAX_PATH * 4];
    DWORD len = GetModuleFileNameW(NULL, exe_path, (DWORD)(sizeof(exe_path) / sizeof(exe_path[0])));
    if (len > 0 && len < sizeof(exe_path) / sizeof(exe_path[0])) {
        wchar_t* sep = wcsrchr(exe_path, L'\\');
        wchar_t* fsep = wcsrchr(exe_path, L'/');
        if (fsep && (!sep || fsep > sep)) sep = fsep;
        if (sep) {
            *sep = L'\0';
            wchar_t ico_path[MAX_PATH * 4];
            _snwprintf(ico_path, sizeof(ico_path) / sizeof(ico_path[0]) - 1, L"%ls\\icon.ico", exe_path);
            ico_path[sizeof(ico_path) / sizeof(ico_path[0]) - 1] = L'\0';
            if (!g_icon_small) {
                g_icon_small = (HICON)LoadImageW(NULL, ico_path, IMAGE_ICON, sm_x, sm_y, LR_LOADFROMFILE);
            }
            if (!g_icon_big) {
                g_icon_big = (HICON)LoadImageW(NULL, ico_path, IMAGE_ICON, lg_x, lg_y, LR_LOADFROMFILE);
            }
        }
    }
}

void cefhost_platform_configure_window(void* raw_hwnd) {
    HWND hwnd = (HWND)raw_hwnd;
    if (!hwnd) return;

    load_app_icons_once();
    if (g_icon_small) {
        SendMessageW(hwnd, WM_SETICON, ICON_SMALL, (LPARAM)g_icon_small);
    }
    if (g_icon_big) {
        SendMessageW(hwnd, WM_SETICON, ICON_BIG, (LPARAM)g_icon_big);
    }

    /* Opt into Windows 10/11 dark window chrome/borders so frameless dark windows avoid light flashes. */
    BOOL dark = TRUE;
    if (FAILED(DwmSetWindowAttribute(hwnd, 20 /* DWMWA_USE_IMMERSIVE_DARK_MODE */, &dark, sizeof(dark)))) {
        (void)DwmSetWindowAttribute(hwnd, 19 /* pre-20H1 DWMWA_USE_IMMERSIVE_DARK_MODE */, &dark, sizeof(dark));
    }
}

int cefhost_platform_app_is_active(void) {
    const char* bg = getenv("APEXCODE_BACKGROUND");
    if (bg && strcmp(bg, "1") == 0) return 0;
    const char* na = getenv("APEXCODE_NO_ACTIVATE");
    if (na && strcmp(na, "1") == 0) return 0;
    HWND fg = GetForegroundWindow();
    if (!fg) return 0;
    DWORD fg_pid = 0;
    GetWindowThreadProcessId(fg, &fg_pid);
    return (fg_pid == GetCurrentProcessId()) ? 1 : 0;
}

static void copy_str(char* dst, size_t dst_len, const char* src) {
    if (!dst || dst_len == 0) return;
    if (!src) {
        dst[0] = '\0';
        return;
    }
    strncpy(dst, src, dst_len - 1);
    dst[dst_len - 1] = '\0';
}

static void normalize_slashes_w(wchar_t* s) {
    if (!s) return;
    for (; *s; s++) {
        if (*s == L'/') *s = L'\\';
    }
}

static HMODULE load_dll_altered_w(const wchar_t* path) {
    if (!path || !*path) return NULL;
    wchar_t full[MAX_PATH * 4];
    DWORD n = GetFullPathNameW(path, (DWORD)(sizeof(full) / sizeof(full[0])), full, NULL);
    if (n > 0 && n < sizeof(full) / sizeof(full[0])) {
        normalize_slashes_w(full);
        return LoadLibraryExW(full, NULL, LOAD_WITH_ALTERED_SEARCH_PATH);
    }
    return LoadLibraryExW(path, NULL, LOAD_WITH_ALTERED_SEARCH_PATH);
}

void* cefhost_platform_load_lib(const char* explicit_path,
                                char* err_buf,
                                size_t err_len,
                                char* resolved_fw_dir,
                                size_t fw_len,
                                char* resolved_bundle_dir,
                                size_t bundle_len) {
    copy_str(resolved_fw_dir, fw_len, "");
    copy_str(resolved_bundle_dir, bundle_len, "");
    copy_str(err_buf, err_len, "");

    if (explicit_path && *explicit_path) {
        int wlen = MultiByteToWideChar(CP_UTF8, 0, explicit_path, -1, NULL, 0);
        if (wlen > 0) {
            wchar_t* wpath = (wchar_t*)malloc((size_t)wlen * sizeof(wchar_t));
            if (wpath) {
                MultiByteToWideChar(CP_UTF8, 0, explicit_path, -1, wpath, wlen);
                normalize_slashes_w(wpath);
                HMODULE h = load_dll_altered_w(wpath);
                free(wpath);
                if (h) return (void*)h;
            }
        }
    }

    wchar_t exe_path[MAX_PATH * 4];
    DWORD len = GetModuleFileNameW(NULL, exe_path, (DWORD)(sizeof(exe_path) / sizeof(exe_path[0])));
    if (len > 0 && len < sizeof(exe_path) / sizeof(exe_path[0])) {
        wchar_t* sep = wcsrchr(exe_path, L'\\');
        wchar_t* fsep = wcsrchr(exe_path, L'/');
        if (fsep && (!sep || fsep > sep)) sep = fsep;
        if (sep) {
            *sep = L'\0';
            wchar_t dll_path[MAX_PATH * 4];
            _snwprintf(dll_path, sizeof(dll_path) / sizeof(dll_path[0]) - 1, L"%ls\\libcef.dll", exe_path);
            dll_path[sizeof(dll_path) / sizeof(dll_path[0]) - 1] = L'\0';
            HMODULE h = load_dll_altered_w(dll_path);
            if (h) return (void*)h;
        }
    }

    wchar_t env_dir[MAX_PATH * 4];
    DWORD elen = GetEnvironmentVariableW(L"APEXCODE_CEF_DIR", env_dir, (DWORD)(sizeof(env_dir) / sizeof(env_dir[0])));
    if (elen > 0 && elen < sizeof(env_dir) / sizeof(env_dir[0])) {
        normalize_slashes_w(env_dir);
        wchar_t dll_path[MAX_PATH * 4];
        _snwprintf(dll_path, sizeof(dll_path) / sizeof(dll_path[0]) - 1, L"%ls\\Release\\libcef.dll", env_dir);
        dll_path[sizeof(dll_path) / sizeof(dll_path[0]) - 1] = L'\0';
        HMODULE h = load_dll_altered_w(dll_path);
        if (h) return (void*)h;
    }

    HMODULE h = LoadLibraryW(L"libcef.dll");
    if (h) return (void*)h;

    snprintf(err_buf, err_len, "LoadLibrary(libcef.dll) failed (err=%lu)", (unsigned long)GetLastError());
    return NULL;
}

void* cefhost_platform_get_sym(void* lib, const char* name) {
    if (!lib || !name) return NULL;
    return (void*)GetProcAddress((HMODULE)lib, name);
}

char* cefhost_platform_pick_folder(const char* title) {
    HRESULT hr = CoInitializeEx(NULL, COINIT_APARTMENTTHREADED | COINIT_DISABLE_OLE1DDE);
    BOOL did_init = SUCCEEDED(hr);
    char* result = NULL;

    IFileOpenDialog* dialog = NULL;
    hr = CoCreateInstance(&CLSID_FileOpenDialog, NULL, CLSCTX_ALL,
                          &IID_IFileOpenDialog, (void**)&dialog);
    if (SUCCEEDED(hr) && dialog) {
        DWORD opts = 0;
        if (SUCCEEDED(IFileOpenDialog_GetOptions(dialog, &opts))) {
            IFileOpenDialog_SetOptions(dialog, opts | FOS_PICKFOLDERS | FOS_FORCEFILESYSTEM);
        }
        if (title && *title) {
            int wlen = MultiByteToWideChar(CP_UTF8, 0, title, -1, NULL, 0);
            if (wlen > 0) {
                wchar_t* wtitle = (wchar_t*)malloc((size_t)wlen * sizeof(wchar_t));
                if (wtitle) {
                    MultiByteToWideChar(CP_UTF8, 0, title, -1, wtitle, wlen);
                    IFileOpenDialog_SetTitle(dialog, wtitle);
                    free(wtitle);
                }
            }
        }
        if (SUCCEEDED(IFileOpenDialog_Show(dialog, NULL))) {
            IShellItem* item = NULL;
            if (SUCCEEDED(IFileOpenDialog_GetResult(dialog, &item)) && item) {
                PWSTR wpath = NULL;
                if (SUCCEEDED(IShellItem_GetDisplayName(item, SIGDN_FILESYSPATH, &wpath)) && wpath) {
                    int ulen = WideCharToMultiByte(CP_UTF8, 0, wpath, -1, NULL, 0, NULL, NULL);
                    if (ulen > 0) {
                        result = (char*)malloc((size_t)ulen);
                        if (result) {
                            WideCharToMultiByte(CP_UTF8, 0, wpath, -1, result, ulen, NULL, NULL);
                        }
                    }
                    CoTaskMemFree(wpath);
                }
                IShellItem_Release(item);
            }
        }
        IFileOpenDialog_Release(dialog);
    }

    if (did_init) {
        CoUninitialize();
    }
    return result;
}
