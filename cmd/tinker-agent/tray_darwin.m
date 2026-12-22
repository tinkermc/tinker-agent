//go:build darwin && cgo

#import <Cocoa/Cocoa.h>
#import <CoreGraphics/CoreGraphics.h>

extern void goTrayQuit(void);

@interface TinkerTrayDelegate : NSObject <NSApplicationDelegate>
@property (strong, nonatomic) NSStatusItem *statusItem;
@property (copy, nonatomic) NSString *listenAddr;
@end

@implementation TinkerTrayDelegate
- (void)applicationDidFinishLaunching:(NSNotification *)notification {
	[NSApp setActivationPolicy:NSApplicationActivationPolicyAccessory];

	self.statusItem = [[NSStatusBar systemStatusBar] statusItemWithLength:NSVariableStatusItemLength];
	if (self.statusItem.button != nil) {
		self.statusItem.button.title = @"Tinker";
		self.statusItem.button.toolTip = [NSString stringWithFormat:@"Tinker Agent running on %@", self.listenAddr];
	}

	NSMenu *menu = [[NSMenu alloc] init];
	NSString *statusTitle = [NSString stringWithFormat:@"Tinker Agent: Running (%@)", self.listenAddr];
	NSMenuItem *statusItem = [[NSMenuItem alloc] initWithTitle:statusTitle action:nil keyEquivalent:@""];
	[statusItem setEnabled:NO];
	[menu addItem:statusItem];

	[menu addItem:[NSMenuItem separatorItem]];

	NSMenuItem *quitItem = [[NSMenuItem alloc] initWithTitle:@"Quit Tinker Agent" action:@selector(onQuit:) keyEquivalent:@"q"];
	[quitItem setTarget:self];
	[menu addItem:quitItem];

	self.statusItem.menu = menu;
}

- (void)onQuit:(id)sender {
	goTrayQuit();
}
@end

int hasDarwinGUISession(void) {
	CFDictionaryRef dict = CGSessionCopyCurrentDictionary();
	if (dict == NULL) {
		return 0;
	}
	CFRelease(dict);
	return 1;
}

void runDarwinTray(const char *listen) {
	@autoreleasepool {
		[NSApplication sharedApplication];
		TinkerTrayDelegate *delegate = [[TinkerTrayDelegate alloc] init];
		delegate.listenAddr = [NSString stringWithUTF8String:listen];
		[NSApp setDelegate:delegate];
		[NSApp run];
	}
}

void stopDarwinTray(void) {
	dispatch_async(dispatch_get_main_queue(), ^{
		[NSApp stop:nil];
		NSEvent *event = [NSEvent otherEventWithType:NSEventTypeApplicationDefined
		                                    location:NSMakePoint(0, 0)
		                               modifierFlags:0
		                                   timestamp:0
		                                windowNumber:0
		                                     context:nil
		                                     subtype:0
		                                       data1:0
		                                       data2:0];
		[NSApp postEvent:event atStart:YES];
	});
}
