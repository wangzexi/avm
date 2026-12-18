#import "desktop.h"
#import <ImageIO/ImageIO.h>
#import <Virtualization/Virtualization.h>
#import <dlfcn.h>
#import <math.h>

extern void avmScreenReply(uint64_t request, int status, int width, int height, const void *data, size_t length);
extern int avmScreenRequestActive(uint64_t request);

static void avmScreenFail(uint64_t request, enum avmScreenStatus status) {
    avmScreenReply(request, status, 0, 0, NULL, 0);
}

static void avmWithGuestWindow(uint64_t request, void (^work)(VZVirtualMachineView *, NSWindow *)) {
    dispatch_async(dispatch_get_main_queue(), ^{
        if (!avmScreenRequestActive(request)) return;
        VZVirtualMachineView *view = avmDesktopGuestView();
        NSWindow *window = view.window;
        if (!window || window.windowNumber <= 0) {
            avmScreenFail(request, avmScreenWindowInvisible);
            return;
        }
        work(view, window);
    });
}

void avmScreenGeometry(const double screenRect[4], double desktopTop, double scale, double crop[4], int pixels[2]) {
    // Quartz 以主显示器左上角为原点，AppKit 以主显示器左下角为原点。
    crop[0] = screenRect[0];
    crop[1] = desktopTop - (screenRect[1] + screenRect[3]);
    crop[2] = screenRect[2];
    crop[3] = screenRect[3];
    pixels[0] = (int)lround(screenRect[2] * scale);
    pixels[1] = (int)lround(screenRect[3] * scale);
}

typedef struct {
    CGRect crop;
    int width, height;
} AVMScreenGeometry;

static BOOL avmGuestGeometry(VZVirtualMachineView *view, NSWindow *window, AVMScreenGeometry *geometry) {
    NSScreen *primary = NSScreen.screens.firstObject;
    if (!primary || !window.screen || !window.visible || window.miniaturized || !window.onActiveSpace ||
        view.hiddenOrHasHiddenAncestor || NSIsEmptyRect(view.bounds)) return NO;

    NSRect screen = [window convertRectToScreen:[view convertRect:view.bounds toView:nil]];
    double rect[] = {NSMinX(screen), NSMinY(screen), NSWidth(screen), NSHeight(screen)};
    double crop[4];
    int pixels[2];
    avmScreenGeometry(rect, NSMaxY(primary.frame), window.backingScaleFactor, crop, pixels);
    *geometry = (AVMScreenGeometry){CGRectMake(crop[0], crop[1], crop[2], crop[3]), pixels[0], pixels[1]};
    return geometry->width > 0 && geometry->height > 0;
}

void avmScreenSize(uint64_t request) {
    avmWithGuestWindow(request, ^(VZVirtualMachineView *view, NSWindow *window) {
        AVMScreenGeometry geometry;
        if (!avmGuestGeometry(view, window, &geometry)) {
            avmScreenFail(request, avmScreenWindowInvisible);
            return;
        }
        avmScreenReply(request, avmScreenOK, geometry.width, geometry.height, NULL, 0);
    });
}

static enum avmScreenStatus avmEncodeScreen(CGImageRef image, AVMScreenGeometry geometry, NSMutableData *data) {
    size_t width = (size_t)geometry.width, height = (size_t)geometry.height;
    // 跨不同缩放的显示器时，Quartz 返回的像素尺寸可能与窗口 backing 不同。
    CGColorSpaceRef color = CGColorSpaceCreateWithName(kCGColorSpaceSRGB);
    if (!color) return avmScreenEncodeFailed;
    CGContextRef bitmap = CGBitmapContextCreate(NULL, width, height, 8, 0, color,
        kCGBitmapByteOrder32Big | kCGImageAlphaPremultipliedLast);
    CGColorSpaceRelease(color);
    if (!bitmap) return avmScreenEncodeFailed;
    CGContextSetBlendMode(bitmap, kCGBlendModeCopy);
    CGContextDrawImage(bitmap, CGRectMake(0, 0, width, height), image);

    // Quartz 可能用透明黑图报告捕获失败。预乘后的 RGB 同时排除全黑和全透明。
    const uint8_t *pixels = CGBitmapContextGetData(bitmap);
    size_t stride = CGBitmapContextGetBytesPerRow(bitmap);
    BOOL hasContent = NO;
    for (size_t y = 0; y < height && !hasContent; y++) {
        const uint8_t *row = pixels + y * stride;
        for (size_t x = 0; x < width; x++, row += 4) {
            if (row[0] || row[1] || row[2]) {
                hasContent = YES;
                break;
            }
        }
    }
    if (!hasContent) {
        CGContextRelease(bitmap);
        return avmScreenNoFrame;
    }

    CGImageRef normalized = CGBitmapContextCreateImage(bitmap);
    CGContextRelease(bitmap);
    if (!normalized) return avmScreenEncodeFailed;
    CGImageDestinationRef output = CGImageDestinationCreateWithData(
        (__bridge CFMutableDataRef)data, CFSTR("public.png"), 1, NULL);
    BOOL encoded = NO;
    if (output) {
        CGImageDestinationAddImage(output, normalized, NULL);
        encoded = CGImageDestinationFinalize(output);
        CFRelease(output);
    }
    CGImageRelease(normalized);
    return encoded && data.length ? avmScreenOK : avmScreenEncodeFailed;
}

void avmScreenTakeShot(uint64_t request) {
    avmWithGuestWindow(request, ^(VZVirtualMachineView *view, NSWindow *window) {
        AVMScreenGeometry geometry;
        if (!avmGuestGeometry(view, window, &geometry)) {
            avmScreenFail(request, avmScreenWindowInvisible);
            return;
        }

        // 当前 SDK 已禁止直接调用这个公开接口，只在运行时查找。
        typedef CGImageRef (*CaptureWindow)(CGRect, CGWindowListOption, CGWindowID, CGWindowImageOption);
        CaptureWindow capture = (CaptureWindow)dlsym(RTLD_DEFAULT, "CGWindowListCreateImage");
        if (!capture) {
            avmScreenFail(request, avmScreenUnavailable);
            return;
        }
        CGImageRef image = capture(geometry.crop, kCGWindowListOptionIncludingWindow,
            (CGWindowID)window.windowNumber, kCGWindowImageBestResolution);
        if (!image) {
            avmScreenFail(request, avmScreenNoFrame);
            return;
        }
        dispatch_async(dispatch_get_global_queue(QOS_CLASS_USER_INITIATED, 0), ^{
            @autoreleasepool {
                NSMutableData *data = [NSMutableData data];
                if (avmScreenRequestActive(request)) {
                    enum avmScreenStatus status = avmEncodeScreen(image, geometry, data);
                    if (status == avmScreenOK) {
                        avmScreenReply(request, status, geometry.width, geometry.height, data.bytes, data.length);
                    } else {
                        avmScreenFail(request, status);
                    }
                }
                CGImageRelease(image);
            }
        });
    });
}

void avmScreenPoint(int width, int height, int x, int y, const double rect[4], int flipped, double point[2]) {
    // 输入落到 PNG 像素中心，方向需与视图坐标系一致。
    point[0] = rect[0] + (x + 0.5) * rect[2] / width;
    double offset = (y + 0.5) * rect[3] / height;
    point[1] = rect[1] + (flipped ? offset : rect[3] - offset);
}

enum avmEventKind {
    keyDown = 1, keyUp, flagsChanged, mouseMove, leftDown, leftUp, rightDown, rightUp, mouseDrag, scroll,
};

static void avmInjectEvent(VZVirtualMachineView *view, int width, int height, AVMScreenEvent event) {
    NSTimeInterval now = NSProcessInfo.processInfo.systemUptime;
    NSInteger number = view.window.windowNumber;
    if (event.kind <= flagsChanged) {
        NSEventType type = event.kind == flagsChanged ? NSEventTypeFlagsChanged :
            event.kind == keyDown ? NSEventTypeKeyDown : NSEventTypeKeyUp;
        NSEvent *key = [NSEvent keyEventWithType:type location:NSZeroPoint modifierFlags:event.flags
            timestamp:now windowNumber:number context:nil characters:@"" charactersIgnoringModifiers:@"" isARepeat:NO keyCode:event.code];
        switch (event.kind) {
            case keyDown: [view keyDown:key]; break;
            case keyUp: [view keyUp:key]; break;
            case flagsChanged: [view flagsChanged:key]; break;
        }
        return;
    }
    if (event.kind == scroll) {
        if (!event.count) return;
        // 仅用 CGEvent 构造滚轮事件，交给子电脑视图，不投递到主电脑会话。
        CGEventRef wheel = CGEventCreateScrollWheelEvent(NULL, kCGScrollEventUnitLine, 1, event.count);
        if (wheel) {
            [view scrollWheel:[NSEvent eventWithCGEvent:wheel]];
            CFRelease(wheel);
        }
        return;
    }
    static const NSEventType types[] = {NSEventTypeMouseMoved, NSEventTypeLeftMouseDown,
        NSEventTypeLeftMouseUp, NSEventTypeRightMouseDown, NSEventTypeRightMouseUp, NSEventTypeLeftMouseDragged};
    NSRect bounds = view.bounds;
    double rect[] = {bounds.origin.x, bounds.origin.y, bounds.size.width, bounds.size.height};
    double xy[2];
    avmScreenPoint(width, height, event.x, event.y, rect, view.isFlipped, xy);
    NSPoint point = [view convertPoint:NSMakePoint(xy[0], xy[1]) toView:nil];
    float pressure = event.kind == leftDown || event.kind == rightDown || event.kind == mouseDrag ? 1 : 0;
    NSEvent *mouse = [NSEvent mouseEventWithType:types[event.kind - mouseMove] location:point modifierFlags:0
        timestamp:now windowNumber:number context:nil eventNumber:0 clickCount:event.count pressure:pressure];
    switch (event.kind) {
        case mouseMove: [view mouseMoved:mouse]; break;
        case leftDown: [view mouseDown:mouse]; break;
        case leftUp: [view mouseUp:mouse]; break;
        case rightDown: [view rightMouseDown:mouse]; break;
        case rightUp: [view rightMouseUp:mouse]; break;
        case mouseDrag: [view mouseDragged:mouse]; break;
    }
}

void avmScreenInject(uint64_t request, int width, int height, const AVMScreenEvent *events, unsigned count) {
    NSData *copy = count ? [NSData dataWithBytes:events length:count * sizeof(*events)] : nil;
    avmWithGuestWindow(request, ^(VZVirtualMachineView *view, NSWindow *window) {
        if (width) {
            AVMScreenGeometry geometry;
            if (!avmGuestGeometry(view, window, &geometry)) {
                avmScreenFail(request, avmScreenWindowInvisible);
                return;
            }
            // 视图可能在 Go 校验坐标后改变尺寸，注入前在主线程再核对一次。
            if (geometry.width != width || geometry.height != height) {
                avmScreenFail(request, avmScreenResized);
                return;
            }
        }
        const AVMScreenEvent *batch = copy.bytes;
        for (unsigned i = 0; i < count; i++) {
            @autoreleasepool { avmInjectEvent(view, width, height, batch[i]); }
        }
        avmScreenReply(request, avmScreenOK, 0, 0, NULL, 0);
    });
}
