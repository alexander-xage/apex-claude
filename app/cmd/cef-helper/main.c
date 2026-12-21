/*
 * Tiny cross-platform CEF subprocess helper executable (GPU, Renderer, Plugin, Utility, Alerts).
 * Loads Chromium Embedded Framework dynamically with zero C++ wrapper and zero CMake.
 *
 * CRITICAL: cef_api_hash(CEF_API_VERSION, 0) MUST be called immediately after loading CEF
 * and BEFORE cef_execute_process.
 */
#include <stdio.h>
#include <stdlib.h>
#include <string.h>

#include "include/cef_api_hash.h"
#include "include/capi/cef_app_capi.h"

typedef const char* (*cef_api_hash_fn)(int version, int entry);
typedef int (*cef_execute_process_fn)(const cef_main_args_t* args,
                                      cef_app_t* application,
                                      void* windows_sandbox_info);

#if defined(_WIN32)
#include <windows.h>

int APIENTRY WinMain(HINSTANCE hInstance, HINSTANCE hPrevInstance, LPSTR lpCmdLine, int nCmdShow) {
    (void)hPrevInstance;
    (void)lpCmdLine;
    (void)nCmdShow;

    char exe_path[MAX_PATH * 4];
    DWORD len = GetModuleFileNameA(NULL, exe_path, (DWORD)sizeof(exe_path));
    if (len == 0 || len >= sizeof(exe_path)) {
        return 1;
    }
    char* sep = strrchr(exe_path, '\\');
    if (!sep) {
        sep = strrchr(exe_path, '/');
    }
    if (!sep) {
        return 1;
    }
    *sep = '\0';

    char dll_path[MAX_PATH * 4];
    snprintf(dll_path, sizeof(dll_path), "%s\\libcef.dll", exe_path);
    HMODULE lib = LoadLibraryExA(dll_path, NULL, LOAD_WITH_ALTERED_SEARCH_PATH);
    if (!lib) {
        const char* env_dir = getenv("APEXCODE_CEF_DIR");
        if (env_dir && *env_dir) {
            snprintf(dll_path, sizeof(dll_path), "%s\\Release\\libcef.dll", env_dir);
            lib = LoadLibraryExA(dll_path, NULL, LOAD_WITH_ALTERED_SEARCH_PATH);
        }
    }
    if (!lib) {
        fprintf(stderr, "apexcode-helper: failed to load libcef.dll\n");
        return 1;
    }

    cef_api_hash_fn api_hash = (cef_api_hash_fn)GetProcAddress(lib, "cef_api_hash");
    cef_execute_process_fn exec_proc = (cef_execute_process_fn)GetProcAddress(lib, "cef_execute_process");
    if (!api_hash || !exec_proc) {
        fprintf(stderr, "apexcode-helper: missing CEF symbols\n");
        return 1;
    }
    (void)api_hash(CEF_API_VERSION, 0);

    cef_main_args_t args;
    args.instance = hInstance;
    return exec_proc(&args, NULL, NULL);
}

#elif defined(__APPLE__)
#include <dlfcn.h>
#include <libgen.h>
#include <limits.h>
#include <mach-o/dyld.h>

static void* open_framework_mac(void) {
    char raw_path[PATH_MAX];
    uint32_t size = (uint32_t)sizeof(raw_path);
    if (_NSGetExecutablePath(raw_path, &size) == 0) {
        char real_path[PATH_MAX];
        const char* base = realpath(raw_path, real_path) ? real_path : raw_path;

        /* Helper lives at: <App>.app/Contents/Frameworks/<App> Helper*.app/Contents/MacOS/<App> Helper*
         * 4x dirname yields <App>.app/Contents/Frameworks. */
        char buf[PATH_MAX];
        strncpy(buf, base, sizeof(buf) - 1);
        buf[sizeof(buf) - 1] = '\0';
        for (int i = 0; i < 4; i++) {
            char tmp[PATH_MAX];
            const char* parent = dirname(buf);
            strncpy(tmp, parent, sizeof(tmp) - 1);
            tmp[sizeof(tmp) - 1] = '\0';
            strncpy(buf, tmp, sizeof(buf) - 1);
            buf[sizeof(buf) - 1] = '\0';
        }
        char fw_path[PATH_MAX];
        snprintf(fw_path, sizeof(fw_path),
                 "%s/Chromium Embedded Framework.framework/Chromium Embedded Framework", buf);
        void* h = dlopen(fw_path, RTLD_LAZY | RTLD_LOCAL | RTLD_FIRST);
        if (h) return h;

        /* Alternate layout if invoked directly from a nested Frameworks subdir. */
        snprintf(fw_path, sizeof(fw_path),
                 "%s/Frameworks/Chromium Embedded Framework.framework/Chromium Embedded Framework", buf);
        h = dlopen(fw_path, RTLD_LAZY | RTLD_LOCAL | RTLD_FIRST);
        if (h) return h;
    }
    const char* env_dir = getenv("APEXCODE_CEF_DIR");
    if (env_dir && *env_dir) {
        char fw_path[PATH_MAX];
        snprintf(fw_path, sizeof(fw_path),
                 "%s/Release/Chromium Embedded Framework.framework/Chromium Embedded Framework", env_dir);
        return dlopen(fw_path, RTLD_LAZY | RTLD_LOCAL | RTLD_FIRST);
    }
    return NULL;
}

int main(int argc, char* argv[]) {
    void* lib = open_framework_mac();
    if (!lib) {
        fprintf(stderr, "apexcode-helper: failed to load Chromium Embedded Framework: %s\n", dlerror());
        return 1;
    }
    cef_api_hash_fn api_hash = (cef_api_hash_fn)dlsym(lib, "cef_api_hash");
    cef_execute_process_fn exec_proc = (cef_execute_process_fn)dlsym(lib, "cef_execute_process");
    if (!api_hash || !exec_proc) {
        fprintf(stderr, "apexcode-helper: missing CEF symbols\n");
        return 1;
    }
    (void)api_hash(CEF_API_VERSION, 0);

    cef_main_args_t args;
    args.argc = argc;
    args.argv = argv;
    return exec_proc(&args, NULL, NULL);
}

#else /* Linux */
#include <dlfcn.h>
#include <libgen.h>
#include <limits.h>
#include <unistd.h>

static void* open_libcef_linux(void) {
    char exe_path[PATH_MAX];
    ssize_t n = readlink("/proc/self/exe", exe_path, sizeof(exe_path) - 1);
    if (n > 0) {
        exe_path[n] = '\0';
        char* d = dirname(exe_path);
        char so_path[PATH_MAX];
        snprintf(so_path, sizeof(so_path), "%s/libcef.so", d);
        void* h = dlopen(so_path, RTLD_LAZY | RTLD_LOCAL);
        if (h) return h;
    }
    const char* env_dir = getenv("APEXCODE_CEF_DIR");
    if (env_dir && *env_dir) {
        char so_path[PATH_MAX];
        snprintf(so_path, sizeof(so_path), "%s/Release/libcef.so", env_dir);
        return dlopen(so_path, RTLD_LAZY | RTLD_LOCAL);
    }
    return dlopen("libcef.so", RTLD_LAZY | RTLD_LOCAL);
}

int main(int argc, char* argv[]) {
    void* lib = open_libcef_linux();
    if (!lib) {
        fprintf(stderr, "apexcode-helper: failed to load libcef.so: %s\n", dlerror());
        return 1;
    }
    cef_api_hash_fn api_hash = (cef_api_hash_fn)dlsym(lib, "cef_api_hash");
    cef_execute_process_fn exec_proc = (cef_execute_process_fn)dlsym(lib, "cef_execute_process");
    if (!api_hash || !exec_proc) {
        fprintf(stderr, "apexcode-helper: missing CEF symbols\n");
        return 1;
    }
    (void)api_hash(CEF_API_VERSION, 0);

    cef_main_args_t args;
    args.argc = argc;
    args.argv = argv;
    return exec_proc(&args, NULL, NULL);
}
#endif
