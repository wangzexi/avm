#import <AVFoundation/AVFoundation.h>
#include <stdint.h>
extern void avmMicrophoneFinished(uintptr_t callback, int granted);

int avmMicrophoneStatus(void) {
    return (int)[AVCaptureDevice authorizationStatusForMediaType:AVMediaTypeAudio];
}

void avmRequestMicrophone(uintptr_t callback) {
    [AVCaptureDevice requestAccessForMediaType:AVMediaTypeAudio completionHandler:^(BOOL granted) {
        avmMicrophoneFinished(callback, granted ? 1 : 0);
    }];
}
