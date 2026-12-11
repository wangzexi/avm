#include <stdint.h>

// What a window asks of Go. The routing page also receives these numbers back
// in the "action" field of its updates.
enum avmAction {
    avmActionShutdown = 1,
    avmActionOpenNetwork = 9,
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
    avmActionImage = 34,
    avmActionTrace = 35,
};

void avmDesktopPrepare(void *view, uintptr_t callback);
void avmDesktopRun(void);
// inDock is for the first-run window, which is the whole application then.
void avmRoutingRun(uintptr_t callback, int inDock);
void avmActivateProcess(int pid);
void avmDesktopStop(void);
void avmDesktopMessage(const char *message);
void avmDesktopNetwork(int ok);
void avmDesktopShowToolbar(void);
void avmDesktopPlanOpen(const char *html);
void avmDesktopPlanUpdate(const char *json);
void avmDesktopKey(uint16_t code, uint64_t flags);
void avmDesktopClick(double x, double y);
int avmDesktopSnapshot(const char *path);
int avmDesktopVNCPort(void);
