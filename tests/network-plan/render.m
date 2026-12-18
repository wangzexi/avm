#import <AppKit/AppKit.h>
#import <WebKit/WebKit.h>

static void fail(NSString *reason) {
    fprintf(stderr, "%s\n", reason.UTF8String);
    exit(1);
}

static NSString *readText(const char *path) {
    NSError *error = nil;
    NSString *value = [NSString stringWithContentsOfFile:@(path) encoding:NSUTF8StringEncoding error:&error];
    if (value == nil) fail(error.localizedDescription);
    return value;
}

static id readJSON(const char *path) {
    NSError *error = nil;
    NSData *data = [readText(path) dataUsingEncoding:NSUTF8StringEncoding];
    id value = [NSJSONSerialization JSONObjectWithData:data options:0 error:&error];
    if (value == nil) fail(error.localizedDescription);
    return value;
}

@interface PageCheck : NSObject <WKNavigationDelegate, WKScriptMessageHandler>
@property (copy) NSString *page;
@property (copy) NSString *observerScript;
@property (copy) NSString *assertions;
@property (copy) NSDictionary *fixtures;
@property (copy) NSString *outputDirectory;
@property (strong) WKWebView *view;
@property (copy) NSArray *lightPalette;
@property (copy) NSString *label;
@property NSUInteger index;
@property BOOL ready;
@property BOOL custom;
@property BOOL failed;
- (void)next;
@end

@implementation PageCheck
- (void)next {
    if (self.index == 6) exit(self.failed ? 1 : 0);
    self.custom = self.index >= 4;
    NSString *scenario = self.custom ? @"custom" : self.index < 2 ? @"configured" : @"empty";
    BOOL dark = self.index % 2 == 1;
    self.label = [NSString stringWithFormat:@"%@-%@", scenario, dark ? @"dark" : @"light"];
    self.ready = NO;
    WKWebViewConfiguration *config = [WKWebViewConfiguration new];
    config.websiteDataStore = WKWebsiteDataStore.nonPersistentDataStore;
    [config.userContentController addScriptMessageHandler:self name:@"avmPlan"];
    // 必须在页面脚本之前监听，避免漏掉初始化错误。
    [config.userContentController addUserScript:[[WKUserScript alloc] initWithSource:self.observerScript
        injectionTime:WKUserScriptInjectionTimeAtDocumentStart forMainFrameOnly:YES]];
    self.view = [[WKWebView alloc] initWithFrame:NSMakeRect(0, 0, 1060, 640) configuration:config];
    self.view.appearance = [NSAppearance appearanceNamed:dark ? NSAppearanceNameDarkAqua : NSAppearanceNameAqua];
    self.view.navigationDelegate = self;
    [self.view loadHTMLString:self.page baseURL:nil];
}

- (void)userContentController:(WKUserContentController *)controller didReceiveScriptMessage:(WKScriptMessage *)message {
    if (message.webView != self.view || ![message.body isKindOfClass:NSDictionary.class]) return;
    if ([message.body[@"action"] isEqual:@"ready"]) self.ready = YES;
    if (!self.custom || ![message.body[@"action"] isEqual:@"save"]) return;
    NSString *rules = message.body[@"rules"];
    NSDictionary *request = [NSJSONSerialization JSONObjectWithData:[rules dataUsingEncoding:NSUTF8StringEncoding] options:0 error:NULL];
    if (request[@"edit"] == nil) return;
    if (![request[@"edit"] isEqual:@{@"op": @"split", @"id": @"custom-office", @"target": @"other"}]
        || ![request[@"request"] isEqual:self.fixtures[@"custom-drop"][@"request"]]) {
        fail(@"自定义目的地拖拽桥接请求不符");
    }
    [self.view callAsyncJavaScript:@"window.avmPlanUpdate(reply)" arguments:@{@"reply": self.fixtures[@"custom-drop"]}
        inFrame:nil inContentWorld:WKContentWorld.pageWorld completionHandler:^(id _, NSError *error) {
        if (error != nil) fail(error.localizedDescription);
    }];
}

- (void)webView:(WKWebView *)view decidePolicyForNavigationAction:(WKNavigationAction *)action
    decisionHandler:(void (^)(WKNavigationActionPolicy))decide {
    decide([action.request.URL.absoluteString isEqualToString:@"about:blank"]
        ? WKNavigationActionPolicyAllow : WKNavigationActionPolicyCancel);
}

- (void)webView:(WKWebView *)view didFailProvisionalNavigation:(WKNavigation *)navigation withError:(NSError *)error {
    fail([NSString stringWithFormat:@"%@：%@", self.label, error.localizedDescription]);
}

- (void)webView:(WKWebView *)view didFailNavigation:(WKNavigation *)navigation withError:(NSError *)error {
    [self webView:view didFailProvisionalNavigation:navigation withError:error];
}

- (void)webViewWebContentProcessDidTerminate:(WKWebView *)view {
    fail([NSString stringWithFormat:@"%@：WebKit 内容进程退出", self.label]);
}

- (void)webView:(WKWebView *)view didFinishNavigation:(WKNavigation *)navigation {
    BOOL configured = self.index < 2 || self.custom, dark = self.index % 2 == 1;
    NSString *scenario = self.custom ? @"custom" : configured ? @"configured" : @"empty";
    NSDictionary *arguments = @{
        @"fixture": self.fixtures[scenario],
        @"controls": self.fixtures[@"link-settings"],
        @"configured": @(configured), @"custom": @(self.custom), @"theme": dark ? @"dark" : @"light", @"capture": @(self.outputDirectory != nil),
    };
    [view callAsyncJavaScript:self.assertions arguments:arguments inFrame:nil inContentWorld:WKContentWorld.pageWorld
        completionHandler:^(id value, NSError *error) {
        if (error != nil) {
            NSString *detail = error.userInfo[@"WKJavaScriptExceptionMessage"] ?: error.localizedDescription;
            fail([NSString stringWithFormat:@"%@：%@", self.label, detail]);
        }
        NSMutableArray *problems = [value[@"failures"] mutableCopy];
        NSArray *palette = value[@"palette"];
        if (!self.ready) [problems addObject:@"页面未通过桥接发送 ready"];
        if (!dark) self.lightPalette = palette;
        else if ([palette[0] isEqual:self.lightPalette[0]] || [palette[1] isEqual:self.lightPalette[1]]) {
            [problems addObject:@"深浅外观的背景或文字颜色相同"];
        }
        if (problems.count) {
            self.failed = YES;
            for (NSString *problem in problems) fprintf(stderr, "%s：%s\n", self.label.UTF8String, problem.UTF8String);
        }
        if (self.outputDirectory != nil) {
            NSMutableDictionary *result = [value mutableCopy];
            result[@"failures"] = problems;
            [self capture:result];
        }
        else [self finish:problems.count == 0];
    }];
}

- (void)capture:(NSDictionary *)result {
    NSString *base = [self.outputDirectory stringByAppendingPathComponent:self.label];
    NSError *error = nil;
    NSData *dom = [NSJSONSerialization dataWithJSONObject:result options:NSJSONWritingPrettyPrinted error:&error];
    if (dom == nil || ![dom writeToFile:[base stringByAppendingPathExtension:@"json"] options:NSDataWritingAtomic error:&error]) {
        fail(error.localizedDescription);
    }
    [self.view takeSnapshotWithConfiguration:nil completionHandler:^(NSImage *image, NSError *snapshotError) {
        if (image == nil) {
            fprintf(stderr, "%s：WebKit 无法截图，已保存 DOM（%s）\n", self.label.UTF8String,
                snapshotError.localizedDescription.UTF8String ?: "未知原因");
            [self finish:[result[@"failures"] count] == 0];
            return;
        }
        NSBitmapImageRep *bitmap = [NSBitmapImageRep imageRepWithData:image.TIFFRepresentation];
        NSData *png = [bitmap representationUsingType:NSBitmapImageFileTypePNG properties:@{}];
        NSError *writeError = nil;
        if (png == nil || ![png writeToFile:[base stringByAppendingPathExtension:@"png"] options:NSDataWritingAtomic error:&writeError]) {
            fail(writeError.localizedDescription ?: @"无法编码 PNG 截图");
        }
        [self finish:[result[@"failures"] count] == 0];
    }];
}

- (void)finish:(BOOL)passed {
    if (passed) printf("网络设置渲染通过 %s\n", self.label.UTF8String);
    self.index++;
    [self next];
}
@end

int main(int argc, const char *argv[]) {
    @autoreleasepool {
        if (argc != 5 && argc != 6) fail(@"用法见 scripts/check-page.sh");
        PageCheck *runner = [PageCheck new];
        runner.page = readText(argv[1]);
        runner.observerScript = readText(argv[2]);
        runner.assertions = readText(argv[3]);
        runner.fixtures = readJSON(argv[4]);
        if (argc == 6) runner.outputDirectory = @(argv[5]);
        [NSApplication sharedApplication];
        [NSApp setActivationPolicy:NSApplicationActivationPolicyProhibited];
        dispatch_after(dispatch_time(DISPATCH_TIME_NOW, 12 * NSEC_PER_SEC), dispatch_get_main_queue(), ^{
            fail([NSString stringWithFormat:@"%@：等待 WebKit 渲染或截图超时", runner.label]);
        });
        [runner next];
        [NSApp run];
        return 1;
    }
}
