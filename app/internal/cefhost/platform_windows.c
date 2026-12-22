//go:build windows && cef

#define COBJMACROS
#define WIN32_LEAN_AND_MEAN
#include <windows.h>
#include <objbase.h>
#include <shobjidl.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>

#include "bridge.h"

void cefhost_platform_init_app(const char* app_name) {
    (void)app_name;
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
        HMODULE h = LoadLibraryExA(explicit_path, NULL, LOAD_WITH_ALTERED_SEARCH_PATH);
        if (h) return (void*)h;
    }

    char exe_path[MAX_PATH * 4];
    DWORD len = GetModuleFileNameA(NULL, exe_path, (DWORD)sizeof(exe_path));
    if (len > 0 && len < sizeof(exe_path)) {
        char* sep = strrchr(exe_path, '\\');
        if (!sep) sep = strrchr(exe_path, '/');
        if (sep) {
            *sep = '\0';
            char dll_path[MAX_PATH * 4];
            snprintf(dll_path, sizeof(dll_path), "%s\\libcef.dll", exe_path);
            HMODULE h = LoadLibraryExA(dll_path, NULL, LOAD_WITH_ALTERED_SEARCH_PATH);
            if (h) return (void*)h;
        }
    }

    const char* env_dir = getenv("APEXCODE_CEF_DIR");
    if (env_dir && *env_dir) {
        char dll_path[MAX_PATH * 4];
        snprintf(dll_path, sizeof(dll_path), "%s\\Release\\libcef.dll", env_dir);
        HMODULE h = LoadLibraryExA(dll_path, NULL, LOAD_WITH_ALTERED_SEARCH_PATH);
        if (h) return (void*)h;
    }

    HMODULE h = LoadLibraryA("libcef.dll");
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
