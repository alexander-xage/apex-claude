//go:build linux && cef

#include <dlfcn.h>
#include <libgen.h>
#include <limits.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <sys/wait.h>
#include <unistd.h>

#include "bridge.h"

void cefhost_platform_init_app(const char* app_name) {
    (void)app_name;
}

int cefhost_platform_app_is_active(void) {
    const char* bg = getenv("APEXCODE_BACKGROUND");
    if (bg && strcmp(bg, "1") == 0) return 0;
    const char* na = getenv("APEXCODE_NO_ACTIVATE");
    if (na && strcmp(na, "1") == 0) return 0;
    return 1;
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
        void* h = dlopen(explicit_path, RTLD_LAZY | RTLD_LOCAL);
        if (h) return h;
    }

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
        void* h = dlopen(so_path, RTLD_LAZY | RTLD_LOCAL);
        if (h) return h;
    }

    void* h = dlopen("libcef.so", RTLD_LAZY | RTLD_LOCAL);
    if (h) return h;

    const char* dl_err = dlerror();
    copy_str(err_buf, err_len, dl_err ? dl_err : "libcef.so not found");
    return NULL;
}

void* cefhost_platform_get_sym(void* lib, const char* name) {
    if (!lib || !name) return NULL;
    return dlsym(lib, name);
}

static char* run_picker_cmd(char* const argv[]) {
    int pipefd[2];
    if (pipe(pipefd) != 0) return NULL;

    pid_t pid = fork();
    if (pid < 0) {
        close(pipefd[0]);
        close(pipefd[1]);
        return NULL;
    }
    if (pid == 0) {
        close(pipefd[0]);
        dup2(pipefd[1], STDOUT_FILENO);
        close(pipefd[1]);
        execvp(argv[0], argv);
        _exit(127);
    }

    close(pipefd[1]);
    char buf[PATH_MAX];
    size_t total = 0;
    while (total < sizeof(buf) - 1) {
        ssize_t r = read(pipefd[0], buf + total, sizeof(buf) - 1 - total);
        if (r <= 0) break;
        total += (size_t)r;
    }
    close(pipefd[0]);

    int status = 0;
    waitpid(pid, &status, 0);
    if (!WIFEXITED(status) || WEXITSTATUS(status) != 0 || total == 0) {
        return NULL;
    }
    buf[total] = '\0';
    while (total > 0 && (buf[total - 1] == '\n' || buf[total - 1] == '\r')) {
        buf[--total] = '\0';
    }
    if (total == 0) return NULL;
    return strdup(buf);
}

char* cefhost_platform_pick_folder(const char* title) {
    const char* t = (title && *title) ? title : "Select Folder";
    char* zenity_args[] = {"zenity", "--file-selection", "--directory", "--title", (char*)t, NULL};
    char* out = run_picker_cmd(zenity_args);
    if (out) return out;

    char* kdialog_args[] = {"kdialog", "--getexistingdirectory", ".", "--title", (char*)t, NULL};
    return run_picker_cmd(kdialog_args);
}
