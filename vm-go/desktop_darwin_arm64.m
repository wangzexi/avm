#import <AppKit/AppKit.h>
#import <AVFoundation/AVFoundation.h>
#import <Virtualization/Virtualization.h>
#import <WebKit/WebKit.h>
#import "desktop.h"

extern void avmDesktopAction(uintptr_t callback, int action, char *path);

// The way to the window controls in full screen, where the host menu bar and
// title bar stay hidden so they cannot take the pointer from the guest. It is
// a small handle at the top that opens into a toolbar when clicked.
@interface AVMToolbar : NSView
@property (strong) NSStackView *items;
@property (strong) NSTextField *network;
@property BOOL expanded;
@property BOOL dragged;
@property CGFloat grab;
// Where the handle sits, as a fraction of the window's width.
@property CGFloat position;
- (void)expand;
- (void)collapse;
- (void)place;
@end

@interface AVMDesktop : NSObject <NSApplicationDelegate, NSWindowDelegate, WKScriptMessageHandler, WKNavigationDelegate>
@property (strong) AVMToolbar *toolbar;
@property (strong) NSPanel *toolbarPanel;
@property (strong) NSWindow *window;
@property (strong) NSAlert *quitAlert;
@property (strong) NSBox *closingStatus;
@property BOOL systemQuit;
@property BOOL quitting;
@property (strong) NSView *guestView;
@property (strong) NSPanel *networkPlanPanel;
@property (strong) WKWebView *networkPlanView;
@property (strong) NSEvent *settingsMouseDown;
@property uintptr_t callback;
- (void)hideToolbar;
@end

static AVMDesktop *desktop;

static NSRect guestScreenRect(void) {
    NSView *view = desktop.guestView;
    return [view.window convertRectToScreen:[view convertRect:view.bounds toView:nil]];
}

static NSButton *toolbarButton(NSString *symbol, NSString *title, SEL action) {
    NSImage *image = [NSImage imageWithSystemSymbolName:symbol accessibilityDescription:title];
    NSButton *button = [NSButton buttonWithTitle:title image:image target:desktop action:action];
    button.bordered = NO;
    button.refusesFirstResponder = YES;
    button.imagePosition = NSImageLeading;
    button.contentTintColor = NSColor.whiteColor;
    button.attributedTitle = [[NSAttributedString alloc] initWithString:title
        attributes:@{NSForegroundColorAttributeName: NSColor.whiteColor,
                     NSFontAttributeName: [NSFont systemFontOfSize:13]}];
    return button;
}

@implementation AVMToolbar
- (instancetype)initWithFrame:(NSRect)frame {
    self = [super initWithFrame:frame];
    self.position = 0.5;
    self.wantsLayer = YES;
    self.network = [NSTextField labelWithString:@""];
    self.network.font = [NSFont systemFontOfSize:13];
    self.items = [NSStackView stackViewWithViews:@[
        self.network,
        toolbarButton(@"gearshape", @"设置", @selector(openNetwork:)),
        toolbarButton(@"arrow.down.right.and.arrow.up.left", @"退出全屏", @selector(exitFullScreen:)),
    ]];
    self.items.spacing = 22;
    self.items.edgeInsets = NSEdgeInsetsMake(0, 18, 0, 18);
    self.items.hidden = YES;
    // Sized by -place, not by constraints.
    self.items.translatesAutoresizingMaskIntoConstraints = YES;
    [self addSubview:self.items];
    self.layer.masksToBounds = YES;
    self.accessibilityElement = YES;
    self.accessibilityRole = NSAccessibilityButtonRole;
    self.accessibilityLabel = @"子电脑工具栏";
    return self;
}

- (BOOL)acceptsFirstMouse:(NSEvent *)event { return YES; }

- (void)place {
    NSRect area = guestScreenRect();
    NSSize size = self.expanded ? NSMakeSize(self.items.fittingSize.width, 40) : NSMakeSize(60, 14);
    CGFloat x = MAX(0, MIN(NSWidth(area) * self.position - size.width / 2, NSWidth(area) - size.width));
    [self.window setFrame:NSMakeRect(NSMinX(area) + x, NSMaxY(area) - size.height, size.width, size.height) display:YES];
    self.items.frame = self.bounds;
    self.needsDisplay = YES;
}

- (void)expand {
    self.expanded = YES;
    self.items.hidden = NO;
    [self place];
    [self collapseLater];
}

- (void)collapse {
    [NSObject cancelPreviousPerformRequestsWithTarget:self selector:@selector(collapse) object:nil];
    self.expanded = NO;
    self.items.hidden = YES;
    [self place];
}

- (void)collapseLater {
    [NSObject cancelPreviousPerformRequestsWithTarget:self selector:@selector(collapse) object:nil];
    [self performSelector:@selector(collapse) withObject:nil afterDelay:3];
}

// Rounded at the bottom only, so it looks pulled down from the screen edge.
- (void)drawRect:(NSRect)dirty {
    NSRect body = self.bounds;
    body.size.height += 12;
    [[NSColor colorWithWhite:0.1 alpha:0.85] setFill];
    [[NSBezierPath bezierPathWithRoundedRect:body xRadius:10 yRadius:10] fill];
    if (self.expanded) return;
    [[NSColor colorWithWhite:1 alpha:0.85] setFill];
    NSRect grip = NSMakeRect(NSMidX(self.bounds) - 11, NSMidY(self.bounds) - 1.5, 22, 3);
    [[NSBezierPath bezierPathWithRoundedRect:grip xRadius:1.5 yRadius:1.5] fill];
}

// The guest view hides the host cursor, so put it back while over the toolbar.
- (void)updateTrackingAreas {
    [super updateTrackingAreas];
    for (NSTrackingArea *area in self.trackingAreas) [self removeTrackingArea:area];
    [self addTrackingArea:[[NSTrackingArea alloc] initWithRect:self.bounds
        options:NSTrackingMouseEnteredAndExited | NSTrackingMouseMoved | NSTrackingActiveAlways
        owner:self userInfo:nil]];
}
- (void)mouseEntered:(NSEvent *)event {
    [[NSCursor arrowCursor] set];
    [NSObject cancelPreviousPerformRequestsWithTarget:self selector:@selector(collapse) object:nil];
}
- (void)mouseMoved:(NSEvent *)event { [[NSCursor arrowCursor] set]; }
- (void)mouseExited:(NSEvent *)event { if (self.expanded) [self collapseLater]; }

- (void)mouseDown:(NSEvent *)event {
    self.dragged = NO;
    self.grab = [self.window convertPointToScreen:event.locationInWindow].x - NSMidX(self.window.frame);
}

- (void)mouseDragged:(NSEvent *)event {
    if (self.expanded) return;
    NSRect area = guestScreenRect();
    CGFloat middle = [self.window convertPointToScreen:event.locationInWindow].x - self.grab;
    // 小幅抖动仍按单击处理。
    if (!self.dragged && fabs(middle - NSMidX(self.window.frame)) < 4) return;
    self.dragged = YES;
    self.position = MAX(0, MIN((middle - NSMinX(area)) / NSWidth(area), 1));
    [self place];
}

- (void)mouseUp:(NSEvent *)event {
    if (!self.dragged && !self.expanded) [self expand];
}
@end

@implementation AVMDesktop
- (void)exitFullScreen:(id)sender {
    if (self.window.styleMask & NSWindowStyleMaskFullScreen) [self.window toggleFullScreen:sender];
}

- (NSApplicationPresentationOptions)window:(NSWindow *)window
        willUseFullScreenPresentationOptions:(NSApplicationPresentationOptions)proposed {
    return NSApplicationPresentationFullScreen | NSApplicationPresentationHideMenuBar |
        NSApplicationPresentationHideDock;
}

- (void)windowDidEnterFullScreen:(NSNotification *)notification {
    if (!self.toolbarPanel) {
        // 全屏工具栏盖在子电脑上方，独立窗口让截图仅含子电脑的画面。
        NSPanel *panel = [[NSPanel alloc] initWithContentRect:NSMakeRect(0, 0, 60, 14)
            styleMask:NSWindowStyleMaskBorderless | NSWindowStyleMaskNonactivatingPanel
            backing:NSBackingStoreBuffered defer:NO];
        panel.collectionBehavior = NSWindowCollectionBehaviorFullScreenAuxiliary;
        panel.becomesKeyOnlyIfNeeded = YES;
        panel.hidesOnDeactivate = NO;
        panel.opaque = NO;
        panel.backgroundColor = NSColor.clearColor;
        panel.hasShadow = NO;
        panel.contentView = self.toolbar;
        self.toolbarPanel = panel;
    }
    [self.toolbar collapse];
    [self.window addChildWindow:self.toolbarPanel ordered:NSWindowAbove];
    [self.toolbarPanel orderFront:nil];
}

- (void)windowWillExitFullScreen:(NSNotification *)notification {
    [self hideToolbar];
}

- (void)windowDidResize:(NSNotification *)notification {
    if (self.toolbarPanel.parentWindow) [self.toolbar place];
}

- (void)hideToolbar {
    if (!self.toolbarPanel.parentWindow) return;
    [self.window removeChildWindow:self.toolbarPanel];
    [self.toolbarPanel orderOut:nil];
    [self.toolbar collapse];
}

- (void)openNetwork:(NSButton *)button {
    avmDesktopAction(self.callback, avmActionOpenNetwork, NULL);
}

- (void)addShare:(id)sender {
    NSPanel *settings = self.networkPlanPanel;
    if (!settings || settings.attachedSheet) return;
    NSOpenPanel *panel = [NSOpenPanel openPanel];
    panel.canChooseFiles = NO;
    panel.canChooseDirectories = YES;
    panel.prompt = @"共享";
    panel.message = @"选择要共享给子电脑的文件夹";
    [panel beginSheetModalForWindow:settings completionHandler:^(NSModalResponse response) {
        if (response == NSModalResponseOK && desktop == self)
            avmDesktopAction(self.callback, avmActionAddShare, (char *)panel.URL.path.UTF8String);
    }];
}

- (void)confirmQuit {
    if (!self.window || self.quitAlert || self.quitting) return;
    [self.window deminiaturize:nil];
    [self.window makeKeyAndOrderFront:nil];
    [NSApp activateIgnoringOtherApps:YES];
    NSAlert *alert = [NSAlert new];
    alert.messageText = @"退出并关闭子电脑？";
    alert.informativeText = @"子电脑里没保存的内容可能丢失。";
    [alert addButtonWithTitle:@"退出并关闭"];
    [alert addButtonWithTitle:@"取消"];
    self.quitAlert = alert;
    [alert beginSheetModalForWindow:self.window completionHandler:^(NSModalResponse response) {
        self.quitAlert = nil;
        if (response == NSAlertFirstButtonReturn && desktop == self) {
            self.quitting = YES;
            avmDesktopAction(self.callback, avmActionShutdown, NULL);
        }
    }];
}

- (NSApplicationTerminateReply)applicationShouldTerminate:(NSApplication *)sender {
    if (self.systemQuit || avmSystemQuitEvent()) {
        // 等 Go 回收所有子进程后再答复 macOS。
        self.systemQuit = YES;
        avmDesktopAction(self.callback, avmActionShutdown, NULL);
        return NSTerminateLater;
    }
    if (!self.quitAlert && !self.quitting)
        avmDesktopAction(self.callback, avmActionRequestQuit, NULL);
    return NSTerminateCancel;
}

- (void)userContentController:(WKUserContentController *)controller didReceiveScriptMessage:(WKScriptMessage *)message {
    if (!message.frameInfo.isMainFrame || message.webView != self.networkPlanView ||
        !self.networkPlanPanel.visible || ![message.body isKindOfClass:NSDictionary.class]) return;
    NSString *action = message.body[@"action"];
    if ([action isEqual:@"ready"] || [action isEqual:@"status"]) {
        avmDesktopAction(self.callback, [action isEqual:@"ready"] ? avmActionReady : avmActionStatus, NULL);
    } else if ([action isEqual:@"save"]) {
        NSString *rules = message.body[@"rules"];
        if ([rules isKindOfClass:NSString.class]) avmDesktopAction(self.callback, avmActionSave, (char *)rules.UTF8String);
    } else if ([action isEqual:@"probe"]) {
        NSString *rule = message.body[@"rule"];
        if ([rule isKindOfClass:NSString.class]) avmDesktopAction(self.callback, avmActionProbe, (char *)rule.UTF8String);
    } else if ([action isEqual:@"trace"]) {
        NSString *request = message.body[@"request"];
        if ([request isKindOfClass:NSString.class]) avmDesktopAction(self.callback, avmActionTrace, (char *)request.UTF8String);
    } else if ([action isEqual:@"subscribe"]) {
        NSString *request = message.body[@"request"];
        if ([request isKindOfClass:NSString.class]) avmDesktopAction(self.callback, avmActionSubscribe, (char *)request.UTF8String);
    } else if ([action isEqual:@"settings"]) {
        NSString *request = message.body[@"request"];
        if ([request isKindOfClass:NSString.class]) avmDesktopAction(self.callback, avmActionSettings, (char *)request.UTF8String);
    } else if ([action isEqual:@"drag"]) {
        // 网页的消息到得比鼠标事件晚，这时 currentEvent 常常已经是后面的移动事件，所以用监视器记下的那次按下。
        NSEvent *event = self.settingsMouseDown;
        if (event && (NSEvent.pressedMouseButtons & 1)) [self.networkPlanPanel performWindowDragWithEvent:event];
    } else if ([action isEqual:@"pickFolder"]) {
        [self addShare:nil];
    } else if ([action isEqual:@"setup"]) {
        NSString *request = message.body[@"request"];
        if ([request isKindOfClass:NSString.class]) avmDesktopAction(self.callback, avmActionSetup, (char *)request.UTF8String);
    } else if ([action isEqual:@"close"]) {
        avmDesktopAction(self.callback, avmActionOpenGuest, NULL);
    }
}

- (void)webView:(WKWebView *)webView decidePolicyForNavigationAction:(WKNavigationAction *)action decisionHandler:(void (^)(WKNavigationActionPolicy))decide {
    decide([action.request.URL.absoluteString isEqualToString:@"about:blank"] ?
        WKNavigationActionPolicyAllow : WKNavigationActionPolicyCancel);
}

- (BOOL)windowShouldClose:(NSWindow *)sender {
    if (sender == self.networkPlanPanel) {
        avmDesktopAction(self.callback, avmActionCloseSettings, NULL);
        return YES;
    }
    if (!self.quitAlert && !self.quitting)
        avmDesktopAction(self.callback, avmActionRequestQuit, NULL);
    return NO;
}
@end

static void installMenu(BOOL editing) {
    NSMenu *menu = [NSMenu new];
    NSMenu *app = [[NSMenu alloc] initWithTitle:@"avm"];
    [app addItemWithTitle:@"退出 avm" action:@selector(terminate:) keyEquivalent:@"q"];
    [menu addItemWithTitle:@"avm" action:nil keyEquivalent:@""].submenu = app;
    if (editing) {
        NSMenu *edit = [[NSMenu alloc] initWithTitle:@"编辑"];
        [edit addItemWithTitle:@"剪切" action:@selector(cut:) keyEquivalent:@"x"];
        [edit addItemWithTitle:@"复制" action:@selector(copy:) keyEquivalent:@"c"];
        [edit addItemWithTitle:@"粘贴" action:@selector(paste:) keyEquivalent:@"v"];
        [edit addItemWithTitle:@"全选" action:@selector(selectAll:) keyEquivalent:@"a"];
        [menu addItemWithTitle:@"编辑" action:nil keyEquivalent:@""].submenu = edit;
    }
    NSMenu *window = [[NSMenu alloc] initWithTitle:@"窗口"];
    [window addItemWithTitle:@"退出 avm" action:@selector(performClose:) keyEquivalent:@"w"];
    [menu addItemWithTitle:@"窗口" action:nil keyEquivalent:@""].submenu = window;
    NSApp.mainMenu = menu;
}

static NSButton *titlebarButton(NSString *symbol, NSString *title, SEL action) {
    NSImage *image = [NSImage imageWithSystemSymbolName:symbol accessibilityDescription:title];
    NSButton *button = [NSButton buttonWithImage:image target:desktop action:action];
    button.bordered = NO;
    button.refusesFirstResponder = YES;
    button.toolTip = title;
    button.accessibilityLabel = title;
    [button.widthAnchor constraintEqualToConstant:26].active = YES;
    return button;
}

void avmDesktopPrepare(void *view, uintptr_t callback) {
    [NSApplication sharedApplication];
    [NSApp setActivationPolicy:NSApplicationActivationPolicyRegular];
    desktop = [AVMDesktop new];
    desktop.callback = callback;
    NSApp.delegate = desktop;
    installMenu(NO);
    NSRect frame = NSMakeRect(0, 0, 1152, 720);
    NSWindowStyleMask style = NSWindowStyleMaskTitled | NSWindowStyleMaskClosable |
        NSWindowStyleMaskMiniaturizable | NSWindowStyleMaskResizable;
    NSWindow *window = [[NSWindow alloc] initWithContentRect:frame styleMask:style
                                                     backing:NSBackingStoreBuffered defer:NO];
    window.title = @"子电脑";
    window.minSize = NSMakeSize(550, 400);
    window.delegate = desktop;
    window.releasedWhenClosed = NO;
    window.collectionBehavior = NSWindowCollectionBehaviorFullScreenPrimary;
    desktop.window = window;
    NSView *guestView = (__bridge NSView *)view;
    desktop.guestView = guestView;
    NSStackView *tools = [NSStackView stackViewWithViews:@[
        titlebarButton(@"gearshape", @"设置", @selector(openNetwork:)),
    ]];
    tools.edgeInsets = NSEdgeInsetsMake(0, 0, 0, 8);
    tools.frame = NSMakeRect(0, 0, 40, 24);
    NSTitlebarAccessoryViewController *accessory = [NSTitlebarAccessoryViewController new];
    accessory.view = tools;
    accessory.layoutAttribute = NSLayoutAttributeRight;
    [window addTitlebarAccessoryViewController:accessory];

    guestView.translatesAutoresizingMaskIntoConstraints = NO;
    NSView *content = window.contentView;
    [content addSubview:guestView];
    [NSLayoutConstraint activateConstraints:@[
        [guestView.topAnchor constraintEqualToAnchor:content.topAnchor],
        [guestView.leadingAnchor constraintEqualToAnchor:content.leadingAnchor],
        [guestView.trailingAnchor constraintEqualToAnchor:content.trailingAnchor],
        [guestView.bottomAnchor constraintEqualToAnchor:content.bottomAnchor],
    ]];
    desktop.toolbar = [[AVMToolbar alloc] initWithFrame:NSZeroRect];
    [window center];
    [window makeKeyAndOrderFront:nil];
    [window makeFirstResponder:guestView];
    [NSApp activateIgnoringOtherApps:YES];
}

// The network process owns no VM window: only the settings panel and its sheets.
void avmRoutingRun(uintptr_t callback, int inDock) {
    @autoreleasepool {
        [NSApplication sharedApplication];
        [NSApp setActivationPolicy:inDock ? NSApplicationActivationPolicyRegular : NSApplicationActivationPolicyAccessory];
        desktop = [AVMDesktop new];
        desktop.callback = callback;
        NSApp.delegate = desktop;
        installMenu(YES);
        avmDesktopAction(callback, avmActionOpen, NULL);
        [NSApp run];
        NSApp.delegate = nil;
        desktop = nil;
    }
}

void avmActivateProcess(int pid) {
    dispatch_async(dispatch_get_main_queue(), ^{
        [[NSRunningApplication runningApplicationWithProcessIdentifier:pid]
            activateWithOptions:NSApplicationActivateAllWindows];
    });
}

void avmDesktopRun(void) {
    @autoreleasepool {
        [NSApp run];
        NSApp.delegate = nil;
        desktop.window.delegate = nil;
        [desktop hideToolbar];
        [desktop.window close];
        desktop = nil;
    }
}

void avmDesktopStop(void) {
    CFRunLoopPerformBlock(CFRunLoopGetMain(), kCFRunLoopCommonModes, ^{
        if (desktop.systemQuit) {
            [NSApp replyToApplicationShouldTerminate:YES];
            return;
        }
        [NSApp stop:nil];
        [NSApp postEvent:[NSEvent otherEventWithType:NSEventTypeApplicationDefined
            location:NSZeroPoint modifierFlags:0 timestamp:0 windowNumber:0 context:nil
            subtype:0 data1:0 data2:0] atStart:YES];
    });
    CFRunLoopWakeUp(CFRunLoopGetMain());
}

void avmDesktopConfirmQuit(void) {
    dispatch_async(dispatch_get_main_queue(), ^{ [desktop confirmQuit]; });
}

void avmDesktopClosing(int active, int committed) {
    dispatch_async(dispatch_get_main_queue(), ^{
        if (!desktop.window) return;
        NSString *message = @"正在关闭子电脑…";
        desktop.quitting = desktop.quitting || committed;
        BOOL showing = active || desktop.quitting;
        desktop.window.title = showing ? message : @"子电脑";
        if (desktop.quitting && desktop.quitAlert) {
            [desktop.window endSheet:desktop.quitAlert.window returnCode:NSModalResponseCancel];
        }
        if (showing && !desktop.closingStatus) {
            NSTextField *label = [NSTextField labelWithString:message];
            NSBox *box = [NSBox new];
            box.boxType = NSBoxCustom;
            box.cornerRadius = 8;
            box.borderWidth = 0;
            box.fillColor = NSColor.windowBackgroundColor;
            box.translatesAutoresizingMaskIntoConstraints = NO;
            label.translatesAutoresizingMaskIntoConstraints = NO;
            NSView *content = desktop.window.contentView;
            [content addSubview:box positioned:NSWindowAbove relativeTo:nil];
            [box addSubview:label];
            [NSLayoutConstraint activateConstraints:@[
                [box.centerXAnchor constraintEqualToAnchor:content.centerXAnchor],
                [box.topAnchor constraintEqualToAnchor:content.topAnchor constant:32],
                [label.leadingAnchor constraintEqualToAnchor:box.leadingAnchor constant:16],
                [label.trailingAnchor constraintEqualToAnchor:box.trailingAnchor constant:-16],
                [label.topAnchor constraintEqualToAnchor:box.topAnchor constant:8],
                [label.bottomAnchor constraintEqualToAnchor:box.bottomAnchor constant:-8],
            ]];
            desktop.closingStatus = box;
        }
        desktop.closingStatus.hidden = !showing;
    });
}

void avmDesktopPlanOpen(const char *html) {
    NSString *content = [NSString stringWithUTF8String:html];
    dispatch_async(dispatch_get_main_queue(), ^{
        AVMDesktop *owner = desktop;
        if (!owner || owner.networkPlanPanel.visible) return;
        WKWebViewConfiguration *configuration = [WKWebViewConfiguration new];
        configuration.websiteDataStore = WKWebsiteDataStore.nonPersistentDataStore;
        [configuration.userContentController addScriptMessageHandler:owner name:@"avmPlan"];
        NSRect frame = NSMakeRect(0, 0, 1060, 640);
        NSPanel *panel = [[NSPanel alloc] initWithContentRect:frame
            styleMask:NSWindowStyleMaskTitled | NSWindowStyleMaskClosable | NSWindowStyleMaskResizable |
                NSWindowStyleMaskFullSizeContentView
            backing:NSBackingStoreBuffered defer:NO];
        panel.title = @"子电脑设置";
        // The page draws its own tab bar in the title bar, next to the window buttons.
        // An empty toolbar gives the bar its tall form, so the buttons sit in the middle of it.
        panel.titlebarAppearsTransparent = YES;
        panel.titleVisibility = NSWindowTitleHidden;
        panel.toolbar = [[NSToolbar alloc] initWithIdentifier:@"avmSettings"];
        panel.toolbarStyle = NSWindowToolbarStyleUnified;
        panel.contentMinSize = NSMakeSize(860, 560);
        panel.delegate = owner;
        panel.releasedWhenClosed = NO;
        panel.hidesOnDeactivate = NO;
        WKWebView *web = [[WKWebView alloc] initWithFrame:frame configuration:configuration];
        web.navigationDelegate = owner;
        panel.contentView = web;
        owner.networkPlanPanel = panel;
        __weak AVMDesktop *weakOwner = owner;
        [NSEvent addLocalMonitorForEventsMatchingMask:NSEventMaskLeftMouseDown handler:^NSEvent *(NSEvent *event) {
            if (event.window == weakOwner.networkPlanPanel) weakOwner.settingsMouseDown = event;
            return event;
        }];
        owner.networkPlanView = web;
        [panel center];
        // 用户拖过的大小和位置下次照旧。
        panel.frameAutosaveName = @"AVMSettings";
        [panel makeKeyAndOrderFront:nil];
        [NSApp activateIgnoringOtherApps:YES];
        [web loadHTMLString:content baseURL:nil];
    });
}

void avmDesktopPlanUpdate(const char *json) {
    NSString *value = [NSString stringWithUTF8String:json];
    dispatch_async(dispatch_get_main_queue(), ^{
        AVMDesktop *owner = desktop;
        if (!owner.networkPlanView) return;
        NSString *script = [NSString stringWithFormat:@"window.avmPlanUpdate(%@)", value];
        [owner.networkPlanView evaluateJavaScript:script completionHandler:nil];
    });
}

void avmDesktopNetwork(int ok) {
    dispatch_async(dispatch_get_main_queue(), ^{
        AVMToolbar *toolbar = desktop.toolbar;
        toolbar.network.stringValue = ok ? @"● 网络正常" : @"● 网络没连上";
        toolbar.network.textColor = ok ? NSColor.systemGreenColor : NSColor.systemOrangeColor;
        if (toolbar.expanded) [toolbar place];
    });
}

void avmDesktopMessage(const char *message) {
    NSString *text = [NSString stringWithUTF8String:message];
    dispatch_async(dispatch_get_main_queue(), ^{
        if (!desktop) return;
        NSWindow *host = desktop.networkPlanPanel.visible ? desktop.networkPlanPanel : desktop.window;
        NSAlert *alert = [NSAlert new];
        alert.messageText = text;
        if (!host) {
            fprintf(stderr, "avm-network: %s\n", text.UTF8String);
            avmDesktopAction(desktop.callback, avmActionCloseSettings, NULL);
            return;
        }
        [alert beginSheetModalForWindow:host.attachedSheet ?: host completionHandler:nil];
    });
}

void avmDesktopSetAutoDisplay(int enabled) {
    void (^set)(void) = ^{
        ((VZVirtualMachineView *)desktop.guestView).automaticallyReconfiguresDisplay = enabled != 0;
    };
    if ([NSThread isMainThread]) {
        set();
    } else {
        dispatch_sync(dispatch_get_main_queue(), set);
    }
}

VZVirtualMachineView *avmDesktopGuestView(void) {
    return (VZVirtualMachineView *)desktop.guestView;
}
