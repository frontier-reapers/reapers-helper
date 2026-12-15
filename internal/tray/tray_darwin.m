//go:build darwin && cgo && (dev || production)

#import <Cocoa/Cocoa.h>
#include "_cgo_export.h"

@interface ReapersTrayHandler : NSObject
- (void)onShow:(id)sender;
- (void)onQuit:(id)sender;
@end

@implementation ReapersTrayHandler
- (void)onShow:(id)sender {
	(void)sender;
	rhTrayOnShow();
}

- (void)onQuit:(id)sender {
	(void)sender;
	rhTrayOnQuit();
}
@end

static NSStatusItem *rhStatusItem = nil;
static ReapersTrayHandler *rhTrayHandler = nil;

void rhTrayStart(const void *iconBytes, int iconLen, const char *tooltip) {
	NSData *iconData = nil;
	if (iconBytes != NULL && iconLen > 0) {
		iconData = [NSData dataWithBytes:iconBytes length:(NSUInteger)iconLen];
	}
	NSString *tipStr = @"Reapers Helper";
	if (tooltip != NULL && tooltip[0] != '\0') {
		NSString *decoded = [NSString stringWithUTF8String:tooltip];
		if (decoded != nil) {
			tipStr = decoded;
		}
	}

	dispatch_async(dispatch_get_main_queue(), ^{
		if (rhStatusItem != nil) {
			[[NSStatusBar systemStatusBar] removeStatusItem:rhStatusItem];
			rhStatusItem = nil;
		}
		if (rhTrayHandler == nil) {
			rhTrayHandler = [[ReapersTrayHandler alloc] init];
		}

		NSStatusItem *item = [[NSStatusBar systemStatusBar] statusItemWithLength:NSSquareStatusItemLength];
		NSStatusBarButton *button = item.button;
		if (button != nil) {
			button.toolTip = tipStr;
			if (iconData != nil) {
				NSImage *img = [[NSImage alloc] initWithData:iconData];
				if (img != nil) {
					img.size = NSMakeSize(18.0, 18.0);
					button.image = img;
				}
			}
			if (button.image == nil) {
				button.title = @"RH";
			}
		}

		NSMenu *menu = [[NSMenu alloc] initWithTitle:tipStr];
		NSMenuItem *showItem = [[NSMenuItem alloc] initWithTitle:@"Show Reapers Helper"
		                                                 action:@selector(onShow:)
		                                          keyEquivalent:@""];
		showItem.target = rhTrayHandler;
		[menu addItem:showItem];
		[menu addItem:[NSMenuItem separatorItem]];
		NSMenuItem *quitItem = [[NSMenuItem alloc] initWithTitle:@"Quit Reapers Helper"
		                                                 action:@selector(onQuit:)
		                                          keyEquivalent:@"q"];
		quitItem.target = rhTrayHandler;
		[menu addItem:quitItem];

		item.menu = menu;
		rhStatusItem = item;
	});
}

void rhTrayStop(void) {
	dispatch_async(dispatch_get_main_queue(), ^{
		if (rhStatusItem != nil) {
			[[NSStatusBar systemStatusBar] removeStatusItem:rhStatusItem];
			rhStatusItem = nil;
		}
		rhTrayHandler = nil;
	});
}
