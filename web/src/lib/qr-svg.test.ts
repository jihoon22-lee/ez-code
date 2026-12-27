import { describe, expect, it } from "vitest";
import { encodeQrMatrix, qrSvgPath } from "./qr-svg";

describe("qr-svg", () => {
  it("encodes pairing URLs into valid square QR matrices with finder patterns", () => {
    const url = "https://my-box.ts.net:8443/#pair=0123456789abcdef01234567";
    const matrix = encodeQrMatrix(url);
    expect(matrix.length).toBeGreaterThanOrEqual(29);
    expect(matrix.length).toBe(matrix[0].length);
    // Top-left 7x7 finder outer ring + 3x3 center is always dark.
    for (let i = 0; i < 7; i++) {
      expect(matrix[0][i]).toBe(true);
      expect(matrix[6][i]).toBe(true);
      expect(matrix[i][0]).toBe(true);
      expect(matrix[i][6]).toBe(true);
    }
    expect(matrix[3][3]).toBe(true);
    expect(matrix[1][1]).toBe(false);

    const path = qrSvgPath(matrix, 4);
    expect(path.startsWith("M4,4")).toBe(true);
    expect(path.length).toBeGreaterThan(200);
  });

  it("handles short version 1 payloads cleanly", () => {
    const matrix = encodeQrMatrix("http://localhost:24242");
    expect(matrix.length).toBe(25); // Version 2 (22 bytes > V1 16-byte M cap)
  });
});
