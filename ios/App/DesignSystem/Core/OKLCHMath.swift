import Foundation
import SwiftUI

public struct OKLCHColor: Equatable, Sendable {
    public let l: Double
    public let c: Double
    public let h: Double
    public let alpha: Double

    public init(l: Double, c: Double, h: Double, alpha: Double = 1.0) {
        self.l = l
        self.c = c
        self.h = h
        self.alpha = alpha
    }

    public var swiftUIColor: Color {
        let rgb = OKLCHMath.toGammaSRGB(self)
        return Color(.sRGB, red: rgb.r, green: rgb.g, blue: rgb.b, opacity: alpha)
    }
}

/// Ottosson OKLCH <-> sRGB conversion, gamut bisection, contrast, and alpha compositing.
/// Ported directly from web/src/shared/theme/palette.ts.
enum OKLCHMath {
    struct RGB: Sendable {
        let r: Double
        let g: Double
        let b: Double
    }

    static func linearSRGB(l: Double, c: Double, h: Double) -> RGB {
        let rad = h * .pi / 180.0
        let a = c * cos(rad)
        let b = c * sin(rad)
        let lVal = pow(l + 0.3963377774 * a + 0.2158037573 * b, 3.0)
        let mVal = pow(l - 0.1055613458 * a - 0.0638541728 * b, 3.0)
        let sVal = pow(l - 0.0894841775 * a - 1.291485548 * b, 3.0)
        return RGB(
            r: 4.0767416621 * lVal - 3.3077115913 * mVal + 0.2309699292 * sVal,
            g: -1.2684380046 * lVal + 2.6097574011 * mVal - 0.3413193965 * sVal,
            b: -0.0041960863 * lVal - 0.7034186147 * mVal + 1.707614701 * sVal
        )
    }

    static func clamp01(_ x: Double) -> Double {
        min(1.0, max(0.0, x))
    }

    static func encode(_ x: Double) -> Double {
        x <= 0.0031308 ? 12.92 * x : 1.055 * pow(x, 1.0 / 2.4) - 0.055
    }

    static func decode(_ x: Double) -> Double {
        x <= 0.04045 ? x / 12.92 : pow((x + 0.055) / 1.055, 2.4)
    }

    static func maxChroma(l: Double, h: Double) -> Double {
        var lo = 0.0
        var hi = 0.4
        for _ in 0..<28 {
            let mid = (lo + hi) * 0.5
            let rgb = linearSRGB(l: l, c: mid, h: h)
            if rgb.r >= -1e-4 && rgb.r <= 1.0 + 1e-4 &&
               rgb.g >= -1e-4 && rgb.g <= 1.0 + 1e-4 &&
               rgb.b >= -1e-4 && rgb.b <= 1.0 + 1e-4 {
                lo = mid
            } else {
                hi = mid
            }
        }
        return lo
    }

    static func luminance(l: Double, c: Double, h: Double) -> Double {
        let rgb = linearSRGB(l: l, c: c, h: h)
        return 0.2126 * clamp01(rgb.r) + 0.7152 * clamp01(rgb.g) + 0.0722 * clamp01(rgb.b)
    }

    static func rgbLuminance(_ rgb: RGB) -> Double {
        0.2126 * decode(rgb.r) + 0.7152 * decode(rgb.g) + 0.0722 * decode(rgb.b)
    }

    static func contrast(_ a: Double, _ b: Double) -> Double {
        (max(a, b) + 0.05) / (min(a, b) + 0.05)
    }

    static func toGammaSRGB(_ color: OKLCHColor) -> RGB {
        let lin = linearSRGB(l: color.l, c: color.c, h: color.h)
        return RGB(
            r: encode(clamp01(lin.r)),
            g: encode(clamp01(lin.g)),
            b: encode(clamp01(lin.b))
        )
    }

    static func over(top: OKLCHColor, back: RGB) -> RGB {
        let fg = toGammaSRGB(top)
        let inv = 1.0 - top.alpha
        return RGB(
            r: fg.r * top.alpha + back.r * inv,
            g: fg.g * top.alpha + back.g * inv,
            b: fg.b * top.alpha + back.b * inv
        )
    }

    static func rgbToOklch(_ rgb: RGB) -> OKLCHColor {
        let r = decode(rgb.r)
        let g = decode(rgb.g)
        let b = decode(rgb.b)
        let l = cbrt(0.4122214708 * r + 0.5363015887 * g + 0.0514459929 * b)
        let m = cbrt(0.2119034982 * r + 0.6806995451 * g + 0.1073969566 * b)
        let s = cbrt(0.0883024619 * r + 0.2817188376 * g + 0.6299787005 * b)
        let aVal = 1.9779984951 * l - 2.428592205 * m + 0.4505937099 * s
        let bVal = 0.0259040371 * l + 0.7827717662 * m - 0.808675766 * s
        let c = hypot(aVal, bVal)
        let h = c < 1e-6 ? 0.0 : (atan2(bVal, aVal) * 180.0 / .pi + 360.0).truncatingRemainder(dividingBy: 360.0)
        return OKLCHColor(
            l: 0.2104542553 * l + 0.793617785 * m - 0.0040720468 * s,
            c: c,
            h: h
        )
    }

    static func layer(target: RGB, back: RGB, alpha: Double) -> RGB {
        RGB(
            r: clamp01(back.r + (target.r - back.r) / alpha),
            g: clamp01(back.g + (target.g - back.g) / alpha),
            b: clamp01(back.b + (target.b - back.b) / alpha)
        )
    }

    static func tintFromAccent(_ accent: RGB, k: Double, targetL: Double) -> RGB {
        var lo = -1.0
        var hi = 1.0
        for _ in 0..<40 {
            let mid = (lo + hi) * 0.5
            let candidate = RGB(
                r: clamp01(k * accent.r + mid),
                g: clamp01(k * accent.g + mid),
                b: clamp01(k * accent.b + mid)
            )
            if rgbToOklch(candidate).l < targetL {
                lo = mid
            } else {
                hi = mid
            }
        }
        let b = (lo + hi) * 0.5
        return RGB(
            r: clamp01(k * accent.r + b),
            g: clamp01(k * accent.g + b),
            b: clamp01(k * accent.b + b)
        )
    }
}
