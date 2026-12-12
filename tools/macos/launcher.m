#import <Cocoa/Cocoa.h>

// Launch Services delivers custom URLs as Apple events. The helper forwards
// each URL as a single argument to the Go binary, which validates its shape.
@interface MeshLauncher : NSObject <NSApplicationDelegate>
@property BOOL dispatched;
@end
@implementation MeshLauncher
- (void)launch:(NSArray<NSString *> *)args {
    if (self.dispatched) return;
    self.dispatched = YES;
    NSURL *dir = NSBundle.mainBundle.executableURL.URLByDeletingLastPathComponent;
    NSTask *task = [[NSTask alloc] init];
    task.executableURL = [dir URLByAppendingPathComponent:@"mesh"];
    task.arguments = args;
    NSError *error = nil;
    if (![task launchAndReturnError:&error]) [NSApp presentError:error];
    [NSApp terminate:nil];
}
- (void)application:(NSApplication *)app openURLs:(NSArray<NSURL *> *)urls {
    if (urls.count == 1) [self launch:@[@"video-link", urls.firstObject.absoluteString]];
}
- (void)applicationDidFinishLaunching:(NSNotification *)note {
    dispatch_async(dispatch_get_main_queue(), ^{ [self launch:@[@"serve"]]; });
}
@end
int main(void) {
    @autoreleasepool {
        NSApplication *app = NSApplication.sharedApplication;
        MeshLauncher *delegate = [[MeshLauncher alloc] init];
        app.delegate = delegate;
        [app run];
    }
    return 0;
}
