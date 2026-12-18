#import "desktop.h"
#import <AVFoundation/AVFoundation.h>
#import <CoreImage/CoreImage.h>
#import <ImageIO/ImageIO.h>
#import <IOSurface/IOSurface.h>
#import <Virtualization/Virtualization.h>
#import <objc/message.h>

extern void avmScreenReply(uint64_t request, int status, int width, int height, const void *data, size_t length);
extern int avmScreenRequestActive(uint64_t request);

static void avmScreenFail(uint64_t request, enum avmScreenStatus status) {
    avmScreenReply(request, status, 0, 0, NULL, 0);
}

static void avmWithDisplay(uint64_t request,
    void (^work)(VZVirtualMachineView *, VZGraphicsDisplay *, CGSize)) {
    dispatch_async(dispatch_get_main_queue(), ^{
        if (!avmScreenRequestActive(request)) return;
        VZVirtualMachineView *view = avmDesktopGuestView();
        VZVirtualMachine *vm = view.virtualMachine;
        if (!vm) {
            avmScreenFail(request, avmScreenStopped);
            return;
        }
#if __MAC_OS_X_VERSION_MAX_ALLOWED >= 260000
        if (@available(macOS 26.0, *)) {
            // Go 创建的子电脑有独立的虚拟化队列，视图仍归主线程。
            dispatch_async(vm.queue, ^{
                if (!avmScreenRequestActive(request)) return;
                if (vm.state != VZVirtualMachineStateRunning) {
                    avmScreenFail(request, avmScreenStopped);
                    return;
                }
                VZGraphicsDisplay *display = vm.graphicsDevices.firstObject.displays.firstObject;
                CGSize pixels = display ? display.sizeInPixels : CGSizeZero;
                if (pixels.width <= 0 || pixels.height <= 0) {
                    avmScreenFail(request, avmScreenNoDisplay);
                    return;
                }
                work(view, display, pixels);
            });
            return;
        }
#endif
        avmScreenFail(request, avmScreenUnavailable);
    });
}

void avmScreenSize(uint64_t request) {
    avmWithDisplay(request, ^(VZVirtualMachineView *view, VZGraphicsDisplay *display, CGSize pixels) {
        avmScreenReply(request, avmScreenOK, (int)pixels.width, (int)pixels.height, NULL, 0);
    });
}

static CGImageRef avmCopyScreenImage(id frame, enum avmScreenStatus *status) {
    CFTypeRef value = (__bridge CFTypeRef)frame;
    CFTypeID type = CFGetTypeID(value);
    if (type == CGImageGetTypeID()) return CGImageRetain((CGImageRef)value);
    if (type == IOSurfaceGetTypeID()) {
        static CIContext *context;
        static dispatch_once_t once;
        dispatch_once(&once, ^{ context = [CIContext context]; });
        CIImage *image = [CIImage imageWithIOSurface:(IOSurfaceRef)value];
        if (!image) return NULL;
        return [context createCGImage:image fromRect:image.extent];
    }
    if ([frame isKindOfClass:NSImage.class]) {
        NSImage *image = frame;
        CGImageRef pixels = NULL;
        for (NSImageRep *rep in image.representations) {
            if (![rep isKindOfClass:NSBitmapImageRep.class]) continue;
            CGImageRef candidate = ((NSBitmapImageRep *)rep).CGImage;
            if (candidate && (!pixels || CGImageGetWidth(candidate) * CGImageGetHeight(candidate) >
                CGImageGetWidth(pixels) * CGImageGetHeight(pixels))) pixels = candidate;
        }
        if (!pixels) pixels = [image CGImageForProposedRect:NULL context:nil hints:nil];
        return pixels ? CGImageRetain(pixels) : NULL;
    }
    *status = avmScreenUnknownImage;
    return NULL;
}

static void avmEncodeScreen(uint64_t request, id frame) {
    dispatch_async(dispatch_get_global_queue(QOS_CLASS_USER_INITIATED, 0), ^{
        @autoreleasepool {
            if (!avmScreenRequestActive(request)) return;
            enum avmScreenStatus status = avmScreenEncodeFailed;
            CGImageRef image = avmCopyScreenImage(frame, &status);
            if (!image) {
                avmScreenFail(request, status);
                return;
            }
            NSMutableData *data = [NSMutableData data];
            CGImageDestinationRef output = CGImageDestinationCreateWithData(
                (__bridge CFMutableDataRef)data, CFSTR("public.png"), 1, NULL);
            BOOL encoded = NO;
            if (output) {
                CGImageDestinationAddImage(output, image, NULL);
                encoded = CGImageDestinationFinalize(output);
                CFRelease(output);
            }
            CGImageRelease(image);
            if (encoded && data.length) {
                avmScreenReply(request, avmScreenOK, 0, 0, data.bytes, data.length);
            } else {
                avmScreenFail(request, avmScreenEncodeFailed);
            }
        }
    });
}

void avmScreenTakeShot(uint64_t request) {
    avmWithDisplay(request, ^(VZVirtualMachineView *view, VZGraphicsDisplay *display, CGSize pixels) {
        SEL selector = NSSelectorFromString(@"_takeScreenshotWithCompletionHandler:");
        NSMethodSignature *signature = [display methodSignatureForSelector:selector];
        if (![display respondsToSelector:selector] || signature.numberOfArguments != 3 ||
            strcmp(signature.methodReturnType, "v") != 0 || strcmp([signature getArgumentTypeAtIndex:2], "@?") != 0) {
            avmScreenFail(request, avmScreenUnavailable);
            return;
        }
        void (^completion)(id, NSError *) = ^(id frame, NSError *error) {
            if (error || !frame) {
                avmScreenFail(request, avmScreenNoFrame);
                return;
            }
            avmEncodeScreen(request, frame);
        };
        ((void (*)(id, SEL, void (^)(id, NSError *)))objc_msgSend)(display, selector, completion);
    });
}

void avmScreenPoint(int width, int height, int x, int y, double *rect, int flipped, double *point) {
    NSRect content = AVMakeRectWithAspectRatioInsideRect(
        NSMakeSize(width, height), NSMakeRect(rect[0], rect[1], rect[2], rect[3]));
    // PNG 的像素原点在左上角，AppKit 的视图坐标以点为单位。
    point[0] = NSMinX(content) + (x + 0.5) * NSWidth(content) / width;
    double offset = (y + 0.5) * NSHeight(content) / height;
    point[1] = flipped ? NSMinY(content) + offset : NSMaxY(content) - offset;
}

enum avmEventKind {
    keyDown = 1, keyUp, flagsChanged, mouseMove, leftDown, leftUp, rightDown, rightUp, mouseDrag, scroll,
};

static void avmInjectEvent(VZVirtualMachineView *view, CGSize pixels, AVMScreenEvent event) {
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
    avmScreenPoint((int)pixels.width, (int)pixels.height, event.x, event.y, rect, view.isFlipped, xy);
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
    avmWithDisplay(request, ^(VZVirtualMachineView *view, VZGraphicsDisplay *display, CGSize pixels) {
        if (width && (pixels.width != width || pixels.height != height)) {
            avmScreenFail(request, avmScreenResized);
            return;
        }
        dispatch_async(dispatch_get_main_queue(), ^{
            if (!avmScreenRequestActive(request)) return;
            if (width && NSIsEmptyRect(view.bounds)) {
                avmScreenFail(request, avmScreenNoDisplay);
                return;
            }
            const AVMScreenEvent *batch = copy.bytes;
            for (unsigned i = 0; i < count; i++) {
                @autoreleasepool { avmInjectEvent(view, pixels, batch[i]); }
            }
            avmScreenReply(request, avmScreenOK, 0, 0, NULL, 0);
        });
    });
}
