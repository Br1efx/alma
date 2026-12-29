import ImageIO
import UIKit
import UniformTypeIdentifiers
import XCTest
@testable import Alma

/// A long picture the desktop sent as parts is one picture in the chat.
final class MessagePictureTests: XCTestCase {
    private let cache = "http://localhost:23001/api/gallery/cache/"

    private func file(_ name: String?, _ stored: String, type: String = "image/jpeg", at: String? = nil) -> Part {
        var o: [String: JSONValue] = ["type": "file", "mediaType": .string(type), "url": .string((at ?? cache) + stored)]
        if let name { o["filename"] = .string(name) }
        return Part(.object(o))
    }

    private func urls(_ files: Part...) -> [String] {
        MessagePicture.all(of: files).map { $0.url.replacingOccurrences(of: cache, with: "") }
    }

    func testACutPictureIsOne() {
        let files = [
            file("a.png", "z.png", type: "image/png"),
            file("page (1 of 3).jpg", "a.jpg"), file("page (2 of 3).jpg", "b.jpg"), file("page (3 of 3).jpg", "c.jpg"),
            file("notes.pdf", "n.pdf", type: "application/pdf"),
        ]
        let shown = MessagePicture.all(of: files)
        XCTAssertEqual(shown.map(\.url), [cache + "z.png", cache + "joined/a.jpg,b.jpg,c.jpg"])
        XCTAssertEqual(shown.last?.parts, [cache + "a.jpg", cache + "b.jpg", cache + "c.jpg"])
    }

    func testTwoCutPicturesStayTwo() {
        XCTAssertEqual(
            urls(file("x (1 of 2).jpg", "a.jpg"), file("x (2 of 2).jpg", "b.jpg"),
                 file("x (1 of 2).jpg", "c.jpg"), file("x (2 of 2).jpg", "d.jpg")),
            ["joined/a.jpg,b.jpg", "joined/c.jpg,d.jpg"])
    }

    func testAnythingElseStaysAsSent() {
        // A part is missing, out of order, of another picture, or stored elsewhere.
        XCTAssertEqual(urls(file("x (1 of 2).jpg", "a.jpg")), ["a.jpg"])
        XCTAssertEqual(urls(file("x (2 of 2).jpg", "b.jpg")), ["b.jpg"])
        XCTAssertEqual(urls(file("x (2 of 2).jpg", "b.jpg"), file("x (1 of 2).jpg", "a.jpg")), ["b.jpg", "a.jpg"])
        XCTAssertEqual(urls(file("x (1 of 2).jpg", "a.jpg"), file("y (2 of 2).jpg", "b.jpg")), ["a.jpg", "b.jpg"])
        XCTAssertEqual(urls(file("x (1 of 1).jpg", "a.jpg"), file(nil, "b.jpg")), ["a.jpg", "b.jpg"])
        XCTAssertEqual(
            urls(file("x (1 of 2).jpg", "a.jpg"), file("x (2 of 2).jpg", "AA==", at: "data:image/jpeg;base64,")),
            ["a.jpg", "data:image/jpeg;base64,AA=="])
    }

    // MARK: - Tall-image slicing parity with desktop d1_image_slices.go

    func testPlanSlicesMatchesDesktopRules() {
        XCTAssertEqual(
            AttachmentImage.planSlices(width: 4032, height: 3024),
            [AttachmentImage.SlicePlan(sx: 0, sy: 0, sw: 4032, sh: 3024, width: 1600, height: 1200)]
        )
        XCTAssertEqual(
            AttachmentImage.planSlices(width: 1170, height: 2532),
            [AttachmentImage.SlicePlan(sx: 0, sy: 0, sw: 1170, sh: 2532, width: 739, height: 1600)]
        )
        XCTAssertEqual(
            AttachmentImage.planSlices(width: 800, height: 600),
            [AttachmentImage.SlicePlan(sx: 0, sy: 0, sw: 800, sh: 600, width: 800, height: 600)]
        )
        XCTAssertEqual(AttachmentImage.planSlices(width: 1600, height: 200).count, 1)
        XCTAssertEqual(AttachmentImage.planSlices(width: 400, height: 2000).count, 1)
        XCTAssertEqual(AttachmentImage.planSlices(width: 2880, height: 300).count, 1)
        XCTAssertEqual(AttachmentImage.planSlices(width: 4000, height: 1000).count, 1)

        let phone = AttachmentImage.planSlices(width: 1080, height: 6400)
        XCTAssertEqual(phone.count, 5)
        XCTAssertEqual(phone.first?.sy, 0)
        XCTAssertEqual((phone.last?.sy ?? 0) + (phone.last?.sh ?? 0), 6400, accuracy: 0.01)
        for (i, s) in phone.enumerated() {
            XCTAssertEqual(s.width, 1024)
            XCTAssertEqual(s.height, 1536)
            XCTAssertEqual(s.sx, 0)
            XCTAssertEqual(s.sw, 1080)
            if i > 0 { XCTAssertLessThan(s.sy, phone[i - 1].sy + phone[i - 1].sh) }
        }

        let pano = AttachmentImage.planSlices(width: 9000, height: 800)
        XCTAssertGreaterThanOrEqual(pano.count, 2)
        XCTAssertEqual((pano.last?.sx ?? 0) + (pano.last?.sw ?? 0), 9000, accuracy: 0.01)
        for s in pano {
            XCTAssertEqual(s.width, 1536)
            XCTAssertEqual(s.height, 800)
            XCTAssertEqual(s.sy, 0)
        }

        for h in [29000, 49000, 60000] {
            let extreme = AttachmentImage.planSlices(width: 1080, height: h)
            XCTAssertEqual(extreme.count, AttachmentImage.sliceMax)
            XCTAssertEqual((extreme.last?.sy ?? 0) + (extreme.last?.sh ?? 0), Double(h), accuracy: 0.01)
            XCTAssertLessThan(extreme[0].width, 1024)
            XCTAssertEqual(extreme[0].height, 1536)
        }

        for (w, h) in [(4001, 1000), (5120, 1440), (300, 4000), (1170, 3000)] {
            XCTAssertGreaterThanOrEqual(AttachmentImage.planSlices(width: w, height: h).count, 2)
        }
        XCTAssertTrue(AttachmentImage.planSlices(width: 0, height: 100).isEmpty)
        XCTAssertTrue(AttachmentImage.planSlices(width: 100, height: 0).isEmpty)
    }

    func testSliceNamesRoundTripThroughMessagePicture() {
        XCTAssertEqual(AttachmentImage.sliceName("shot.png", index: 1, count: 3), "shot (2 of 3).jpg")
        XCTAssertEqual(AttachmentImage.sliceName(".png", index: 0, count: 2, mediaType: ""), "image (1 of 2).jpg")
        XCTAssertEqual(AttachmentImage.sliceName("logo.png", index: 0, count: 2, mediaType: "image/png"), "logo (1 of 2).png")

        let parts = (0..<5).map { i in
            file(AttachmentImage.sliceName("photo-1.jpg", index: i, count: 5), "att-\(i).jpg")
        }
        let shown = MessagePicture.all(of: parts)
        XCTAssertEqual(shown.count, 1)
        XCTAssertEqual(shown[0].url, cache + "joined/att-0.jpg,att-1.jpg,att-2.jpg,att-3.jpg,att-4.jpg")
        XCTAssertEqual(shown[0].parts.count, 5)
    }

    private func makeSolidImage(width: Int, height: Int) -> UIImage {
        let format = UIGraphicsImageRendererFormat()
        format.scale = 1
        format.opaque = true
        return UIGraphicsImageRenderer(size: CGSize(width: width, height: height), format: format).image { ctx in
            UIColor.systemBlue.setFill()
            ctx.fill(CGRect(x: 0, y: 0, width: width, height: height))
        }
    }

    private func encodeJPEG(_ image: UIImage, orientation: UInt32? = nil) -> Data? {
        guard let cg = image.cgImage else { return nil }
        let out = NSMutableData()
        guard let dest = CGImageDestinationCreateWithData(out, UTType.jpeg.identifier as CFString, 1, nil) else { return nil }
        let props: CFDictionary? = orientation.map { [kCGImagePropertyOrientation: $0] as [CFString: Any] as CFDictionary }
        CGImageDestinationAddImage(dest, cg, props)
        guard CGImageDestinationFinalize(dest) else { return nil }
        return out as Data
    }

    func testEncodeSlicesNormalTallAndExifRotatedImages() throws {
        // Normal photo keeps single 1600 px JPEG path.
        let normal = try XCTUnwrap(encodeJPEG(makeSolidImage(width: 2000, height: 1000)))
        let normalParts = try XCTUnwrap(AttachmentImage.jpegs(from: normal))
        XCTAssertEqual(normalParts.count, 1)
        let normalImg = try XCTUnwrap(UIImage(data: normalParts[0]))
        XCTAssertEqual(Int((normalImg.size.width * normalImg.scale).rounded()), 1600)
        XCTAssertEqual(Int((normalImg.size.height * normalImg.scale).rounded()), 800)

        // Tall scrolling screenshot produces 5 slices of 1024x1536.
        let tallUI = makeSolidImage(width: 1080, height: 6400)
        let tallData = try XCTUnwrap(encodeJPEG(tallUI))
        for parts in [try XCTUnwrap(AttachmentImage.jpegs(from: tallData)), try XCTUnwrap(AttachmentImage.jpegs(from: tallUI))] {
            XCTAssertEqual(parts.count, 5)
            for p in parts {
                let decoded = try XCTUnwrap(UIImage(data: p))
                XCTAssertEqual(Int((decoded.size.width * decoded.scale).rounded()), 1024)
                XCTAssertEqual(Int((decoded.size.height * decoded.scale).rounded()), 1536)
            }
        }

        // EXIF-rotated (90 deg CW: raw 6400x1080 -> upright 1080x6400) slices vertically as 1024x1536.
        let rotatedData = try XCTUnwrap(encodeJPEG(makeSolidImage(width: 6400, height: 1080), orientation: 6))
        let rotatedParts = try XCTUnwrap(AttachmentImage.jpegs(from: rotatedData))
        XCTAssertEqual(rotatedParts.count, 5)
        for p in rotatedParts {
            let decoded = try XCTUnwrap(UIImage(data: p))
            XCTAssertEqual(Int((decoded.size.width * decoded.scale).rounded()), 1024)
            XCTAssertEqual(Int((decoded.size.height * decoded.scale).rounded()), 1536)
        }
    }

    @MainActor
    func testRefillCollapsesCompleteSliceRunIntoOneChip() throws {
        let jpeg = try XCTUnwrap(makeSolidImage(width: 16, height: 24).jpegData(compressionQuality: 0.8))
        let url = "data:image/jpeg;base64," + jpeg.base64EncodedString()
        let files = [
            ThreadModel.ComposerFile(mediaType: "image/jpeg", dataURL: url, filename: "cat.jpg"),
            ThreadModel.ComposerFile(mediaType: "image/jpeg", dataURL: url, filename: "photo-1 (1 of 3).jpg"),
            ThreadModel.ComposerFile(mediaType: "image/jpeg", dataURL: url, filename: "photo-1 (2 of 3).jpg"),
            ThreadModel.ComposerFile(mediaType: "image/jpeg", dataURL: url, filename: "photo-1 (3 of 3).jpg"),
            ThreadModel.ComposerFile(mediaType: "image/jpeg", dataURL: url, filename: "partial (1 of 2).jpg"),
        ]
        let chips = ComposerView.attachments(from: files)
        XCTAssertEqual(chips.count, 3)
        XCTAssertEqual(chips[0].outgoingFiles.map(\.filename), ["cat.jpg"])
        XCTAssertEqual(
            chips[1].outgoingFiles.map(\.filename),
            ["photo-1 (1 of 3).jpg", "photo-1 (2 of 3).jpg", "photo-1 (3 of 3).jpg"]
        )
        XCTAssertEqual(chips[2].outgoingFiles.map(\.filename), ["partial (1 of 2).jpg"])
    }
}
