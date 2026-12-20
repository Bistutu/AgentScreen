#import "VirtualDisplayBridge.h"

// Private CoreGraphics interface. Keep this translation unit as the only caller.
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
        queue = dispatch_queue_create("dev.agentscreen.virtual-displays", DISPATCH_QUEUE_SERIAL);
    });
    return queue;
}

@implementation SFVirtualDisplay {
    CGVirtualDisplay *_display;
    CGVirtualDisplayDescriptor *_descriptor;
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
        [descriptor instancesRespondToSelector:@selector(setQueue:)] &&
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
    return [self connectWithName:name width:width height:height serial:serial hiDPI:NO error:error];
}

+ (nullable instancetype)connectWithName:(NSString *)name
                                  width:(uint32_t)width
                                 height:(uint32_t)height
                                 serial:(uint32_t)serial
                                  hiDPI:(BOOL)hiDPI
                                  error:(NSError **)error {
    __block SFVirtualDisplay *result = nil;
    __block NSString *failure = @"This macOS version does not expose the required virtual-display API.";
    if ([self isAvailable]) {
        @autoreleasepool {
            @try {
                CGVirtualDisplayDescriptor *descriptor = [NSClassFromString(@"CGVirtualDisplayDescriptor") new];
                descriptor.name = name;
                descriptor.vendorID = 0x4153;
                descriptor.productID = 0x0101;
                if ([descriptor respondsToSelector:@selector(setSerialNum:)]) {
                    descriptor.serialNum = serial;
                }
                if ([descriptor respondsToSelector:@selector(setSerialNumber:)]) {
                    descriptor.serialNumber = serial;
                }
                NSUInteger scale = hiDPI ? 2 : 1;
                descriptor.maxPixelsWide = (unsigned int)(width * scale);
                descriptor.maxPixelsHigh = (unsigned int)(height * scale);
                descriptor.queue = ASVirtualDisplayQueue();
                double ppi = hiDPI ? 220.0 : 110.0;
                descriptor.sizeInMillimeters = CGSizeMake((width * scale) * 25.4 / ppi, (height * scale) * 25.4 / ppi);
                descriptor.whitePoint = CGPointMake(0.3127, 0.3290);
                descriptor.redPrimary = CGPointMake(0.64, 0.33);
                descriptor.greenPrimary = CGPointMake(0.30, 0.60);
                descriptor.bluePrimary = CGPointMake(0.15, 0.06);
                if ([descriptor respondsToSelector:@selector(setTerminationHandler:)]) {
                    descriptor.terminationHandler = nil;
                }

                CGVirtualDisplay *display = [[NSClassFromString(@"CGVirtualDisplay") alloc] initWithDescriptor:descriptor];
                CGVirtualDisplayMode *mode = [[NSClassFromString(@"CGVirtualDisplayMode") alloc]
                    initWithWidth:(NSUInteger)width height:(NSUInteger)height refreshRate:60.0];
                if (display && mode && display.displayID != kCGNullDirectDisplay) {
                    CGVirtualDisplaySettings *settings = [NSClassFromString(@"CGVirtualDisplaySettings") new];
                    settings.hiDPI = hiDPI ? 1 : 0;
                    settings.modes = @[mode];
                    if ([display applySettings:settings]) {
                        SFVirtualDisplay *created = [SFVirtualDisplay new];
                        created->_display = display;
                        created->_descriptor = descriptor;
                        result = created;
                    } else {
                        failure = @"WindowServer rejected the virtual display or its mode.";
                    }
                } else {
                    failure = @"WindowServer rejected the virtual display or its mode.";
                }
            } @catch (NSException *exception) {
                failure = [NSString stringWithFormat:@"Virtual-display API changed (%@).", exception.name];
            }
        }
    }
    if (!result && error) {
        *error = [NSError errorWithDomain:@"AgentScreen.VirtualDisplay" code:1
                                userInfo:@{NSLocalizedDescriptionKey: failure}];
    }
    return result;
}

- (CGDirectDisplayID)displayID {
    return _display ? _display.displayID : kCGNullDirectDisplay;
}

- (void)disconnect {
    if (_descriptor && [_descriptor respondsToSelector:@selector(setTerminationHandler:)]) {
        _descriptor.terminationHandler = nil;
    }
    _display = nil;
    _descriptor = nil;
}

@end
