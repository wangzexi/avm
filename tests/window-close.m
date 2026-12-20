#import "../vm-go/desktop_darwin_arm64.m"

static int lastAction;

void avmDesktopAction(uintptr_t callback, int action, char *path) {
    lastAction = action;
}

int main(void) {
    @autoreleasepool {
        [NSApplication sharedApplication];
        AVMDesktop *owner = [AVMDesktop new];
        NSRect frame = NSMakeRect(0, 0, 100, 100);
        owner.window = [[NSWindow alloc] initWithContentRect:frame
            styleMask:NSWindowStyleMaskTitled | NSWindowStyleMaskClosable
            backing:NSBackingStoreBuffered defer:NO];
        owner.networkPlanPanel = [[NSPanel alloc] initWithContentRect:frame
            styleMask:NSWindowStyleMaskTitled | NSWindowStyleMaskClosable
            backing:NSBackingStoreBuffered defer:NO];
        if (![owner windowShouldClose:owner.networkPlanPanel] || lastAction != avmActionCloseSettings) {
            fprintf(stderr, "关闭设置窗口不应请求关闭子电脑\n");
            return 1;
        }
        lastAction = 0;
        if ([owner windowShouldClose:owner.window] || lastAction != avmActionRequestQuit) {
            fprintf(stderr, "关闭子电脑窗口应请求退出确认\n");
            return 1;
        }
        fprintf(stdout, "窗口关闭行为通过\n");
    }
    return 0;
}
