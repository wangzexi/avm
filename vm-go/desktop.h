#pragma once

#include <stdint.h>

// What a window asks of Go. The routing page also receives these numbers back
// in the "action" field of its updates.
enum avmAction {
    avmActionShutdown = 1,
    avmActionOpenNetwork = 9,
    avmActionRequestQuit = 10,
    avmActionOpenGuest = 11,
    avmActionCloseSettings = 12,
    avmActionOpen = 22,
    avmActionReady = 23,
    avmActionSave = 25,
    avmActionStatus = 26,
    avmActionProbe = 27,
    avmActionSubscribe = 28,
    avmActionSettings = 29,
    avmActionAddShare = 31,
    avmActionExits = 32,
    avmActionSetup = 33,
    avmActionTrace = 35,
};

void avmDesktopPrepare(void *view, uintptr_t callback);
void avmDesktopRun(void);
// inDock is for the first-run window, which is the whole application then.
void avmRoutingRun(uintptr_t callback, int inDock);
void avmActivateProcess(int pid);
void avmDesktopStop(void);
// 视图属性只能在主线程改，来宾显示器的尺寸重设不受此限。
void avmDesktopSetAutoDisplay(int enabled);
void avmDesktopConfirmQuit(void);
void avmDesktopClosing(int active, int committed);
void avmDesktopMessage(const char *message);
void avmDesktopNetwork(int ok);
void avmDesktopPlanOpen(const char *html);
void avmDesktopPlanUpdate(const char *json);
enum avmScreenStatus {
    avmScreenOK, avmScreenWindowInvisible, avmScreenUnavailable,
    avmScreenNoFrame, avmScreenEncodeFailed, avmScreenResized,
};

typedef struct {
    uint8_t kind;
    uint16_t code;
    uint64_t flags;
    int32_t x, y, count;
} AVMScreenEvent;

void avmScreenSize(uint64_t request);
void avmScreenTakeShot(uint64_t request);
void avmScreenInject(uint64_t request, int width, int height, const AVMScreenEvent *events, unsigned count);
void avmScreenGeometry(const double screenRect[4], double desktopTop, double scale, double crop[4], int pixels[2]);
void avmScreenPoint(int width, int height, int x, int y, const double rect[4], int flipped, double point[2]);

#ifdef __OBJC__
#import <AppKit/AppKit.h>
#import <CoreServices/CoreServices.h>

@class VZVirtualMachineView;
VZVirtualMachineView *avmDesktopGuestView(void);

static inline BOOL avmSystemQuitEvent(void) {
    NSAppleEventDescriptor *event = NSAppleEventManager.sharedAppleEventManager.currentAppleEvent;
    OSType reason = [event paramDescriptorForKeyword:kAEQuitReason].enumCodeValue;
    return reason == kAEShutDown || reason == kAERestart || reason == kAEReallyLogOut || reason == kAEQuitAll;
}
#endif
