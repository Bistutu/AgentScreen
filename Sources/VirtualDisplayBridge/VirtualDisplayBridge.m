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
@end

@interface CGVirtualDisplaySettings : NSObject
@property(nonatomic) unsigned int hiDPI;
@property(nonatomic, copy) NSArray *modes;
@end

@interface CGVirtualDisplayMode : NSObject
- (instancetype)initWithWidth:(unsigned int)width
                       height:(unsigned int)height
                  refreshRate:(double)refreshRate;
@end

@interface CGVirtualDisplay : NSObject
- (instancetype)initWithDescriptor:(CGVirtualDisplayDescriptor *)descriptor;
- (BOOL)applySettings:(CGVirtualDisplaySettings *)settings;
@property(nonatomic, readonly) CGDirectDisplayID displayID;
@end

@implementation SFVirtualDisplay {
    CGVirtualDisplay *_display;
}

+ (BOOL)isAvailable {
    Class display = NSClassFromString(@"CGVirtualDisplay");
    Class mode = NSClassFromString(@"CGVirtualDisplayMode");
    Class descriptor = NSClassFromString(@"CGVirtualDisplayDescriptor");
    Class settings = NSClassFromString(@"CGVirtualDisplaySettings");
    return descriptor && settings &&
        [display instancesRespondToSelector:@selector(initWithDescriptor:)] &&
        [display instancesRespondToSelector:@selector(applySettings:)] &&
        [mode instancesRespondToSelector:@selector(initWithWidth:height:refreshRate:)];
}

+ (nullable instancetype)connectWithName:(NSString *)name
                                  width:(uint32_t)width
                                 height:(uint32_t)height
                                 serial:(uint32_t)serial
                                  error:(NSError **)error {
    NSString *failure = @"This macOS version does not expose the required virtual-display API.";
    if ([self isAvailable]) {
        @try {
            CGVirtualDisplayDescriptor *descriptor = [NSClassFromString(@"CGVirtualDisplayDescriptor") new];
            descriptor.name = name;
            descriptor.vendorID = 0x5346;
            descriptor.productID = 0x0101;
            descriptor.serialNum = serial;
            if ([descriptor respondsToSelector:@selector(setSerialNumber:)]) {
                descriptor.serialNumber = serial;
            }
            descriptor.maxPixelsWide = width;
            descriptor.maxPixelsHigh = height;
            descriptor.queue = dispatch_get_global_queue(QOS_CLASS_UTILITY, 0);
            descriptor.sizeInMillimeters = CGSizeMake(width * 25.4 / 110.0, height * 25.4 / 110.0);
            descriptor.whitePoint = CGPointMake(0.3127, 0.3290);
            descriptor.redPrimary = CGPointMake(0.64, 0.33);
            descriptor.greenPrimary = CGPointMake(0.30, 0.60);
            descriptor.bluePrimary = CGPointMake(0.15, 0.06);

            CGVirtualDisplay *display = [[NSClassFromString(@"CGVirtualDisplay") alloc] initWithDescriptor:descriptor];
            CGVirtualDisplayMode *mode = [[NSClassFromString(@"CGVirtualDisplayMode") alloc]
                initWithWidth:width height:height refreshRate:60.0];
            if (display && mode && display.displayID != kCGNullDirectDisplay) {
                CGVirtualDisplaySettings *settings = [NSClassFromString(@"CGVirtualDisplaySettings") new];
                settings.hiDPI = 0;
                settings.modes = @[mode];
                if ([display applySettings:settings]) {
                    SFVirtualDisplay *result = [SFVirtualDisplay new];
                    result->_display = display;
                    return result;
                }
            }
            failure = @"WindowServer rejected the virtual display or its mode.";
        } @catch (NSException *exception) {
            failure = [NSString stringWithFormat:@"Virtual-display API changed (%@).", exception.name];
        }
    }
    if (error) {
        *error = [NSError errorWithDomain:@"Sideframe.VirtualDisplay" code:1
                                userInfo:@{NSLocalizedDescriptionKey: failure}];
    }
    return nil;
}

- (CGDirectDisplayID)displayID {
    return _display.displayID;
}

@end
