#import <CoreGraphics/CoreGraphics.h>
#import <Foundation/Foundation.h>

NS_ASSUME_NONNULL_BEGIN

typedef void (^SFVirtualDisplayTerminationHandler)(CGDirectDisplayID displayID);

@interface SFVirtualDisplay : NSObject

@property (nonatomic, readonly) CGDirectDisplayID displayID;
@property (nonatomic, readonly) BOOL isConnected;
@property (nonatomic, readonly) BOOL isHiDPI;

+ (BOOL)isAvailable;

+ (nullable instancetype)connectWithName:(NSString *)name
                                  width:(uint32_t)width
                                 height:(uint32_t)height
                                 serial:(uint32_t)serial
                                  error:(NSError **)error
    NS_SWIFT_NAME(connect(name:width:height:serial:));

+ (nullable instancetype)connectWithName:(NSString *)name
                                  width:(uint32_t)width
                                 height:(uint32_t)height
                                 serial:(uint32_t)serial
                                  hiDPI:(BOOL)hiDPI
                                  error:(NSError **)error
    NS_SWIFT_NAME(connect(name:width:height:serial:hiDPI:));

+ (nullable instancetype)connectWithName:(NSString *)name
                                  width:(uint32_t)width
                                 height:(uint32_t)height
                                 serial:(uint32_t)serial
                                  hiDPI:(BOOL)hiDPI
                     terminationHandler:(nullable SFVirtualDisplayTerminationHandler)terminationHandler
                                  error:(NSError **)error
    NS_SWIFT_NAME(connect(name:width:height:serial:hiDPI:terminationHandler:));

- (void)disconnect;

@end

NS_ASSUME_NONNULL_END
