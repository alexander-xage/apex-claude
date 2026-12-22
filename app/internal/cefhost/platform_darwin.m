//go:build darwin && cef

#import <Cocoa/Cocoa.h>
#include <dlfcn.h>
#include <libgen.h>
#include <limits.h>
#include <mach-o/dyld.h>
#include <stdlib.h>
#include <string.h>

#include "include/base/cef_build.h"
#include "include/cef_application_mac.h"
#include "bridge.h"

/* Required by CEF on macOS: NSApplication subclass implementing CefAppProtocol. */
@interface ApexCEFApplication : NSApplication <CefAppProtocol> {
@private
    BOOL handlingSendEvent_;
}
@end

@implementation ApexCEFApplication

- (BOOL)isHandlingSendEvent {
    return handlingSendEvent_;
}

- (void)setHandlingSendEvent:(BOOL)handlingSendEvent {
    handlingSendEvent_ = handlingSendEvent;
}

- (void)sendEvent:(NSEvent*)event {
    BOOL prev = handlingSendEvent_;
    handlingSendEvent_ = YES;
    @try {
        [super sendEvent:event];
    } @finally {
        handlingSendEvent_ = prev;
    }
}

/* ApexCode must NEVER programmatically steal OS focus from users or agents.
 * User-initiated clicks, Dock activation, and Cmd+Tab are handled directly by
 * macOS WindowServer/LaunchServices without invoking these methods.
 * A future explicit "Notify" mode can gate opt-in activation here. */
- (void)activateIgnoringOtherApps:(BOOL)flag {
    (void)flag;
}

#if defined(MAC_OS_VERSION_14_0) && MAC_OS_X_VERSION_MAX_ALLOWED >= MAC_OS_VERSION_14_0
- (void)activate {
    /* Intentional no-op: prevent Chromium/CEF internals from stealing focus. */
}
#endif

@end

@interface ApexCEFAppDelegate : NSObject <NSApplicationDelegate>
@end

@implementation ApexCEFAppDelegate

- (NSApplicationTerminateReply)applicationShouldTerminate:(NSApplication*)sender {
    (void)sender;
    /* Route Cmd+Q through CEF's clean shutdown so Go ServiceShutdown() and cef_shutdown() run. */
    cefhost_quit();
    return NSTerminateCancel;
}

- (BOOL)applicationShouldTerminateAfterLastWindowClosed:(NSApplication*)sender {
    (void)sender;
    return NO;
}

@end

static ApexCEFAppDelegate* g_app_delegate = nil;

static void install_main_menu(const char* app_name) {
    NSString* title = (app_name && *app_name)
        ? [NSString stringWithUTF8String:app_name]
        : @"ApexCode";

    NSMenu* mainMenu = [[NSMenu alloc] initWithTitle:@""];

    /* Application Menu */
    NSMenuItem* appItem = [[NSMenuItem alloc] init];
    [mainMenu addItem:appItem];
    NSMenu* appMenu = [[NSMenu alloc] initWithTitle:title];
    [appMenu addItemWithTitle:[NSString stringWithFormat:@"About %@", title]
                       action:@selector(orderFrontStandardAboutPanel:)
                keyEquivalent:@""];
    [appMenu addItem:[NSMenuItem separatorItem]];
    [appMenu addItemWithTitle:[NSString stringWithFormat:@"Hide %@", title]
                       action:@selector(hide:)
                keyEquivalent:@"h"];
    NSMenuItem* hideOthers = [appMenu addItemWithTitle:@"Hide Others"
                                                action:@selector(hideOtherApplications:)
                                         keyEquivalent:@"h"];
    [hideOthers setKeyEquivalentModifierMask:(NSEventModifierFlagCommand | NSEventModifierFlagOption)];
    [appMenu addItemWithTitle:@"Show All"
                       action:@selector(unhideAllApplications:)
                keyEquivalent:@""];
    [appMenu addItem:[NSMenuItem separatorItem]];
    [appMenu addItemWithTitle:[NSString stringWithFormat:@"Quit %@", title]
                       action:@selector(terminate:)
                keyEquivalent:@"q"];
    [appItem setSubmenu:appMenu];

    /* Edit Menu (required for Cmd+Z/X/C/V/A in both shell and embedded Chromium tabs) */
    NSMenuItem* editItem = [[NSMenuItem alloc] init];
    [mainMenu addItem:editItem];
    NSMenu* editMenu = [[NSMenu alloc] initWithTitle:@"Edit"];
    [editMenu addItemWithTitle:@"Undo" action:@selector(undo:) keyEquivalent:@"z"];
    NSMenuItem* redo = [editMenu addItemWithTitle:@"Redo" action:@selector(redo:) keyEquivalent:@"z"];
    [redo setKeyEquivalentModifierMask:(NSEventModifierFlagCommand | NSEventModifierFlagShift)];
    [editMenu addItem:[NSMenuItem separatorItem]];
    [editMenu addItemWithTitle:@"Cut" action:@selector(cut:) keyEquivalent:@"x"];
    [editMenu addItemWithTitle:@"Copy" action:@selector(copy:) keyEquivalent:@"c"];
    [editMenu addItemWithTitle:@"Paste" action:@selector(paste:) keyEquivalent:@"v"];
    [editMenu addItemWithTitle:@"Select All" action:@selector(selectAll:) keyEquivalent:@"a"];
    [editItem setSubmenu:editMenu];

    /* Window Menu (no Cmd+W keyEquivalent here: Cmd+W closes the active tab in the shell
     * rather than terminating the entire host window). */
    NSMenuItem* winItem = [[NSMenuItem alloc] init];
    [mainMenu addItem:winItem];
    NSMenu* winMenu = [[NSMenu alloc] initWithTitle:@"Window"];
    [winMenu addItemWithTitle:@"Minimize" action:@selector(performMiniaturize:) keyEquivalent:@"m"];
    [winMenu addItemWithTitle:@"Close Window" action:@selector(performClose:) keyEquivalent:@""];
    [winItem setSubmenu:winMenu];

    [NSApp setMainMenu:mainMenu];
    [NSApp setWindowsMenu:winMenu];
}

static int is_silent_mode(void) {
    const char* bg = getenv("APEXCODE_BACKGROUND");
    if (bg && strcmp(bg, "1") == 0) return 1;
    const char* na = getenv("APEXCODE_NO_ACTIVATE");
    if (na && strcmp(na, "1") == 0) return 1;
    return 0;
}

void cefhost_platform_init_app(const char* app_name) {
    @autoreleasepool {
        int silent = is_silent_mode();
        ApexCEFApplication* app = (ApexCEFApplication*)[ApexCEFApplication sharedApplication];
        [app setActivationPolicy:(silent ? NSApplicationActivationPolicyProhibited
                                         : NSApplicationActivationPolicyRegular)];
        if (!g_app_delegate) {
            g_app_delegate = [[ApexCEFAppDelegate alloc] init];
        }
        [app setDelegate:g_app_delegate];
        install_main_menu(app_name);
        /* Never call [app activateIgnoringOtherApps:YES]: ApexCode must not steal focus. */
    }
}

int cefhost_platform_app_is_active(void) {
    if (is_silent_mode()) {
        return 0;
    }
    return [NSApp isActive] ? 1 : 0;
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

    /* 1. Explicit override if provided. */
    if (explicit_path && *explicit_path) {
        void* h = dlopen(explicit_path, RTLD_LAZY | RTLD_LOCAL | RTLD_FIRST);
        if (h) {
            char tmp[PATH_MAX];
            copy_str(tmp, sizeof(tmp), explicit_path);
            copy_str(resolved_fw_dir, fw_len, dirname(tmp));
            return h;
        }
    }

    /* 2. App bundle layout: <App>.app/Contents/MacOS/<exe> -> Contents/Frameworks/CEF.framework */
    char raw_exe[PATH_MAX];
    uint32_t sz = (uint32_t)sizeof(raw_exe);
    if (_NSGetExecutablePath(raw_exe, &sz) == 0) {
        char real_exe[PATH_MAX];
        const char* base = realpath(raw_exe, real_exe) ? real_exe : raw_exe;
        char copy[PATH_MAX];
        copy_str(copy, sizeof(copy), base);
        char macos_buf[PATH_MAX];
        copy_str(macos_buf, sizeof(macos_buf), dirname(copy));         /* .../Contents/MacOS */
        char contents_buf[PATH_MAX];
        copy_str(contents_buf, sizeof(contents_buf), dirname(macos_buf)); /* .../Contents */
        char contents_copy[PATH_MAX];
        copy_str(contents_copy, sizeof(contents_copy), contents_buf);
        char bundle_buf[PATH_MAX];
        copy_str(bundle_buf, sizeof(bundle_buf), dirname(contents_copy)); /* .../<App>.app */

        char fw_dir[PATH_MAX];
        char fw_bin[PATH_MAX];
        snprintf(fw_dir, sizeof(fw_dir),
                 "%s/Frameworks/Chromium Embedded Framework.framework", contents_buf);
        snprintf(fw_bin, sizeof(fw_bin), "%s/Chromium Embedded Framework", fw_dir);
        void* h = dlopen(fw_bin, RTLD_LAZY | RTLD_LOCAL | RTLD_FIRST);
        if (h) {
            copy_str(resolved_fw_dir, fw_len, fw_dir);
            copy_str(resolved_bundle_dir, bundle_len, bundle_buf);
            return h;
        }
    }

    /* 3. Development fallback via APEXCODE_CEF_DIR. */
    const char* env_dir = getenv("APEXCODE_CEF_DIR");
    if (env_dir && *env_dir) {
        char fw_dir[PATH_MAX];
        char fw_bin[PATH_MAX];
        snprintf(fw_dir, sizeof(fw_dir),
                 "%s/Release/Chromium Embedded Framework.framework", env_dir);
        snprintf(fw_bin, sizeof(fw_bin), "%s/Chromium Embedded Framework", fw_dir);
        void* h = dlopen(fw_bin, RTLD_LAZY | RTLD_LOCAL | RTLD_FIRST);
        if (h) {
            copy_str(resolved_fw_dir, fw_len, fw_dir);
            return h;
        }
    }

    const char* dl_err = dlerror();
    copy_str(err_buf, err_len, dl_err ? dl_err : "Chromium Embedded Framework not found");
    return NULL;
}

void* cefhost_platform_get_sym(void* lib, const char* name) {
    if (!lib || !name) return NULL;
    return dlsym(lib, name);
}

char* cefhost_platform_pick_folder(const char* title) {
    __block char* result = NULL;
    NSString* nsTitle = (title && *title) ? [NSString stringWithUTF8String:title] : @"Select Folder";

    void (^showPanel)(void) = ^{
        @autoreleasepool {
            NSOpenPanel* panel = [NSOpenPanel openPanel];
            [panel setTitle:nsTitle];
            [panel setCanChooseFiles:NO];
            [panel setCanChooseDirectories:YES];
            [panel setAllowsMultipleSelection:NO];
            [panel setCanCreateDirectories:YES];
            NSInteger resp = [panel runModal];
            if (resp == NSModalResponseOK) {
                NSURL* url = [panel URL];
                if (url) {
                    const char* path = [[url path] UTF8String];
                    if (path && *path) {
                        result = strdup(path);
                    }
                }
            }
        }
    };

    if ([NSThread isMainThread]) {
        showPanel();
    } else {
        dispatch_sync(dispatch_get_main_queue(), showPanel);
    }
    return result;
}
