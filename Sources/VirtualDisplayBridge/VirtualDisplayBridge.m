#import "VirtualDisplayBridge.h"
#import <os/lock.h>

// Private CoreGraphics interface. Keep this translation unit as the only caller.
// Every private selector is checked at runtime via respondsToSelector: for macOS 14-26+ safety.
@interface CGVirtualDisplayDescriptor : NSObject
@property(nonatomic, copy) NSString *name;
@property(nonatomic) unsigned int vendorID;
@property(nonatomic) unsigned int productID;
@property(nonatomic) unsigned int serialNum;
@property(nonatomic) unsigned int serialNumber;
@property(nonatomic) unsigned int maxPixelsWide;
@property(nonatomic) unsigned int maxPixelsHigh;
@property(nonatomic) CGSize sizeInMillimeters;
@property(nonatomic) CGPoint whitePoint;
@property(nonatomic) CGPoint redPrimary;
@property(nonatomic) CGPoint greenPrimary;
@property(nonatomic) CGPoint bluePrimary;
@property(nonatomic, strong) dispatch_queue_t queue;
@property(nonatomic, strong) dispatch_queue_t dispatchQueue;
@property(nonatomic, copy, nullable) void (^terminationHandler)(id, id);
@end

@interface CGVirtualDisplaySettings : NSObject
@property(nonatomic) unsigned int hiDPI;
@property(nonatomic, copy) NSArray *modes;
@end

@interface CGVirtualDisplayMode : NSObject
- (instancetype)initWithWidth:(NSUInteger)width
                       height:(NSUInteger)height
                  refreshRate:(CGFloat)refreshRate;
@end

@interface CGVirtualDisplay : NSObject
- (instancetype)initWithDescriptor:(CGVirtualDisplayDescriptor *)descriptor;
- (BOOL)applySettings:(CGVirtualDisplaySettings *)settings;
@property(nonatomic, readonly) CGDirectDisplayID displayID;
@end

static dispatch_queue_t ASVirtualDisplayQueue(void) {
    static dispatch_queue_t queue;
    static dispatch_once_t onceToken;
    dispatch_once(&onceToken, ^{
        dispatch_queue_attr_t attr = dispatch_queue_attr_make_with_qos_class(
            DISPATCH_QUEUE_SERIAL, QOS_CLASS_USER_INITIATED, 0
        );
        queue = dispatch_queue_create("dev.agentscreen.virtual-displays", attr);
    });
    return queue;
}

@implementation SFVirtualDisplay {
    os_unfair_lock _lock;
    CGVirtualDisplay *_Nullable _display;
    CGVirtualDisplayDescriptor *_Nullable _descriptor;
    CGDirectDisplayID _displayID;
    BOOL _hiDPI;
}

+ (BOOL)isAvailable {
    Class display = NSClassFromString(@"CGVirtualDisplay");
    Class mode = NSClassFromString(@"CGVirtualDisplayMode");
    Class descriptor = NSClassFromString(@"CGVirtualDisplayDescriptor");
    Class settings = NSClassFromString(@"CGVirtualDisplaySettings");
    return display && mode && descriptor && settings &&
        [descriptor instancesRespondToSelector:@selector(setName:)] &&
        [descriptor instancesRespondToSelector:@selector(setVendorID:)] &&
        [descriptor instancesRespondToSelector:@selector(setProductID:)] &&
        ([descriptor instancesRespondToSelector:@selector(setSerialNum:)] ||
         [descriptor instancesRespondToSelector:@selector(setSerialNumber:)]) &&
        [descriptor instancesRespondToSelector:@selector(setMaxPixelsWide:)] &&
        [descriptor instancesRespondToSelector:@selector(setMaxPixelsHigh:)] &&
        ([descriptor instancesRespondToSelector:@selector(setQueue:)] ||
         [descriptor instancesRespondToSelector:@selector(setDispatchQueue:)]) &&
        [settings instancesRespondToSelector:@selector(setHiDPI:)] &&
        [settings instancesRespondToSelector:@selector(setModes:)] &&
        [display instancesRespondToSelector:@selector(initWithDescriptor:)] &&
        [display instancesRespondToSelector:@selector(applySettings:)] &&
        [display instancesRespondToSelector:@selector(displayID)] &&
        [mode instancesRespondToSelector:@selector(initWithWidth:height:refreshRate:)];
}

+ (nullable instancetype)connectWithName:(NSString *)name
                                  width:(uint32_t)width
                                 height:(uint32_t)height
                                 serial:(uint32_t)serial
                                  error:(NSError **)error {
    return [self connectWithName:name
                          width:width
                         height:height
                         serial:serial
                          hiDPI:NO
             terminationHandler:nil
                          error:error];
}

+ (nullable instancetype)connectWithName:(NSString *)name
                                  width:(uint32_t)width
                                 height:(uint32_t)height
                                 serial:(uint32_t)serial
                                  hiDPI:(BOOL)hiDPI
                                  error:(NSError **)error {
    return [self connectWithName:name
                          width:width
                         height:height
                         serial:serial
                          hiDPI:hiDPI
             terminationHandler:nil
                          error:error];
}

+ (nullable instancetype)connectWithName:(NSString *)name
                                  width:(uint32_t)width
                                 height:(uint32_t)height
                                 serial:(uint32_t)serial
                                  hiDPI:(BOOL)hiDPI
                     terminationHandler:(nullable SFVirtualDisplayTerminationHandler)terminationHandler
                                  error:(NSError **)error {
    NSString *failure = @"This macOS version does not expose the required virtual-display API.";
    if (width < 640 || height < 640 || width > 3840 || height > 3840) {
        if (error) {
            *error = [NSError errorWithDomain:@"AgentScreen.VirtualDisplay"
                                         code:2
                                     userInfo:@{NSLocalizedDescriptionKey: @"Display resolution out of supported bounds."}];
        }
        return nil;
    }

    if ([self isAvailable]) {
        @try {
            @autoreleasepool {
                Class descriptorClass = NSClassFromString(@"CGVirtualDisplayDescriptor");
                Class displayClass = NSClassFromString(@"CGVirtualDisplay");
                Class modeClass = NSClassFromString(@"CGVirtualDisplayMode");
                Class settingsClass = NSClassFromString(@"CGVirtualDisplaySettings");

                CGVirtualDisplayDescriptor *descriptor = [descriptorClass new];
                if ([descriptor respondsToSelector:@selector(setName:)]) {
                    descriptor.name = name;
                }
                if ([descriptor respondsToSelector:@selector(setVendorID:)]) {
                    descriptor.vendorID = 0x4153;
                }
                if ([descriptor respondsToSelector:@selector(setProductID:)]) {
                    descriptor.productID = 0x0101;
                }
                if ([descriptor respondsToSelector:@selector(setSerialNum:)]) {
                    descriptor.serialNum = serial;
                }
                if ([descriptor respondsToSelector:@selector(setSerialNumber:)]) {
                    descriptor.serialNumber = serial;
                }

                BOOL effectiveHiDPI = hiDPI && (width * 2 <= 7680) && (height * 2 <= 4320);
                NSUInteger scale = effectiveHiDPI ? 2 : 1;
                NSUInteger backingWidth = (NSUInteger)width * scale;
                NSUInteger backingHeight = (NSUInteger)height * scale;
                double ppi = effectiveHiDPI ? 220.0 : 110.0;

                if ([descriptor respondsToSelector:@selector(setMaxPixelsWide:)]) {
                    descriptor.maxPixelsWide = (unsigned int)backingWidth;
                }
                if ([descriptor respondsToSelector:@selector(setMaxPixelsHigh:)]) {
                    descriptor.maxPixelsHigh = (unsigned int)backingHeight;
                }
                dispatch_queue_t queue = ASVirtualDisplayQueue();
                if ([descriptor respondsToSelector:@selector(setQueue:)]) {
                    descriptor.queue = queue;
                } else if ([descriptor respondsToSelector:@selector(setDispatchQueue:)]) {
                    descriptor.dispatchQueue = queue;
                }
                if ([descriptor respondsToSelector:@selector(setSizeInMillimeters:)]) {
                    descriptor.sizeInMillimeters = CGSizeMake(
                        (double)backingWidth * 25.4 / ppi,
                        (double)backingHeight * 25.4 / ppi
                    );
                }
                // Standard sRGB/Rec.709 CIE 1931 chromaticity coordinates.
                if ([descriptor respondsToSelector:@selector(setWhitePoint:)]) {
                    descriptor.whitePoint = CGPointMake(0.3127, 0.3290);
                }
                if ([descriptor respondsToSelector:@selector(setRedPrimary:)]) {
                    descriptor.redPrimary = CGPointMake(0.64, 0.33);
                }
                if ([descriptor respondsToSelector:@selector(setGreenPrimary:)]) {
                    descriptor.greenPrimary = CGPointMake(0.30, 0.60);
                }
                if ([descriptor respondsToSelector:@selector(setBluePrimary:)]) {
                    descriptor.bluePrimary = CGPointMake(0.15, 0.06);
                }

                SFVirtualDisplay *result = [SFVirtualDisplay new];
                result->_lock = OS_UNFAIR_LOCK_INIT;
                result->_hiDPI = effectiveHiDPI;

                if ([descriptor respondsToSelector:@selector(setTerminationHandler:)]) {
                    if (terminationHandler) {
                        __weak SFVirtualDisplay *weakResult = result;
                        descriptor.terminationHandler = ^(id _unusedDisplay, id _unusedError) {
                            (void)_unusedDisplay;
                            (void)_unusedError;
                            SFVirtualDisplay *strongResult = weakResult;
                            CGDirectDisplayID terminatedID = strongResult ? strongResult.displayID : kCGNullDirectDisplay;
                            [strongResult disconnect];
                            if (terminatedID != kCGNullDirectDisplay) {
                                terminationHandler(terminatedID);
                            }
                        };
                    } else {
                        descriptor.terminationHandler = nil;
                    }
                }

                CGVirtualDisplay *display = [[displayClass alloc] initWithDescriptor:descriptor];
                CGVirtualDisplayMode *logicalMode = [[modeClass alloc]
                    initWithWidth:(NSUInteger)width height:(NSUInteger)height refreshRate:60.0];

                if (display && logicalMode && display.displayID != kCGNullDirectDisplay) {
                    CGVirtualDisplaySettings *settings = [settingsClass new];
                    if ([settings respondsToSelector:@selector(setHiDPI:)]) {
                        settings.hiDPI = effectiveHiDPI ? 1 : 0;
                    }
                    NSMutableArray *modes = [NSMutableArray arrayWithObject:logicalMode];
                    if (effectiveHiDPI) {
                        CGVirtualDisplayMode *nativeMode = [[modeClass alloc]
                            initWithWidth:backingWidth height:backingHeight refreshRate:60.0];
                        if (nativeMode) {
                            [modes addObject:nativeMode];
                        }
                    }
                    if ([settings respondsToSelector:@selector(setModes:)]) {
                        settings.modes = modes;
                    }
                    if ([display applySettings:settings]) {
                        os_unfair_lock_lock(&result->_lock);
                        result->_display = display;
                        result->_descriptor = descriptor;
                        result->_displayID = display.displayID;
                        os_unfair_lock_unlock(&result->_lock);
                        return result;
                    }
                }
                failure = @"WindowServer rejected the virtual display or its mode.";
            }
        } @catch (NSException *exception) {
            failure = [NSString stringWithFormat:@"Virtual-display API changed (%@).", exception.name];
        }
    }

    if (error) {
        *error = [NSError errorWithDomain:@"AgentScreen.VirtualDisplay"
                                     code:1
                                 userInfo:@{NSLocalizedDescriptionKey: failure}];
    }
    return nil;
}

- (CGDirectDisplayID)displayID {
    os_unfair_lock_lock(&_lock);
    CGDirectDisplayID current = _displayID;
    os_unfair_lock_unlock(&_lock);
    return current;
}

- (BOOL)isConnected {
    os_unfair_lock_lock(&_lock);
    BOOL connected = (_display != nil);
    os_unfair_lock_unlock(&_lock);
    return connected;
}

- (BOOL)isHiDPI {
    return _hiDPI;
}

- (void)disconnect {
    CGVirtualDisplay *toRelease = nil;
    CGVirtualDisplayDescriptor *descriptorToClear = nil;
    os_unfair_lock_lock(&_lock);
    toRelease = _display;
    descriptorToClear = _descriptor;
    _display = nil;
    _descriptor = nil;
    os_unfair_lock_unlock(&_lock);

    if (descriptorToClear && [descriptorToClear respondsToSelector:@selector(setTerminationHandler:)]) {
        descriptorToClear.terminationHandler = nil;
    }
    if (toRelease != nil || descriptorToClear != nil) {
        @autoreleasepool {
            toRelease = nil;
            descriptorToClear = nil;
        }
    }
}

- (void)dealloc {
    [self disconnect];
}

@end
