#import <AVFoundation/AVFoundation.h>

// Asking without a usage description, as in a test binary, ends the process.
void avmAskMicrophone(void) {
    if (![NSBundle.mainBundle objectForInfoDictionaryKey:@"NSMicrophoneUsageDescription"]) return;
    [AVCaptureDevice requestAccessForMediaType:AVMediaTypeAudio completionHandler:^(BOOL granted) {}];
}
