// Built as the signed, bundled nexodesk-keychain utility. Secrets use stdin.
import Foundation
import Security

struct Request: Decodable { let action: String; let token: String? }
struct Reply: Encodable { let ok: Bool; let token: String? }
let service = "site.mclary.nexodesk.management:https://desk.mclary.site"
let account = "owner"
func finish(_ ok: Bool, _ token: String? = nil) -> Never {
    if let data = try? JSONEncoder().encode(Reply(ok: ok, token: token)) {
        FileHandle.standardOutput.write(data)
    }
    exit(ok ? 0 : 1)
}
var input = Data()
while input.count <= 8192 {
    let chunk = FileHandle.standardInput.readData(ofLength: min(1024, 8193 - input.count))
    if chunk.isEmpty { break }
    input.append(chunk)
}
guard input.count <= 8192, let request = try? JSONDecoder().decode(Request.self, from: input) else { finish(false) }
let query: [String: Any] = [kSecClass as String: kSecClassGenericPassword,
                          kSecAttrService as String: service,
                          kSecAttrAccount as String: account]
switch request.action {
case "read":
    var readQuery = query
    readQuery[kSecReturnData as String] = true
    readQuery[kSecMatchLimit as String] = kSecMatchLimitOne
    var result: CFTypeRef?
    let status = SecItemCopyMatching(readQuery as CFDictionary, &result)
    if status == errSecItemNotFound { finish(true, "") }
    guard status == errSecSuccess, let data = result as? Data,
          let token = String(data: data, encoding: .utf8) else { finish(false) }
    finish(true, token)
case "write":
    guard let token = request.token, token.count >= 32, token.count <= 256,
          token.range(of: "^[A-Za-z0-9_-]+$", options: .regularExpression) != nil,
          let data = token.data(using: .utf8) else { finish(false) }
    let update = [kSecValueData as String: data]
    var status = SecItemUpdate(query as CFDictionary, update as CFDictionary)
    if status == errSecItemNotFound {
        var add = query
        add[kSecValueData as String] = data
        add[kSecAttrLabel as String] = "NexoDesk trusted device"
        status = SecItemAdd(add as CFDictionary, nil)
    }
    finish(status == errSecSuccess)
case "delete":
    let status = SecItemDelete(query as CFDictionary)
    finish(status == errSecSuccess || status == errSecItemNotFound)
default: finish(false)
}
