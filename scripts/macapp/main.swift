// mate.app: a window on the page that `mate app` serves. It runs that server
// (its own copy of mate, in Resources) while it is open, and the server
// starts the core when none runs. Mates, Crews and the core go on without it.
import AppKit
import WebKit

let workspaceKey = "workspace"  // also an argument: mate.app/…/mate-app -workspace <dir>
let mateKey = "mate"  // the page of the Mate shown last, where the app opens again
let madeWorkspace = "mate app workspace "  // what the server writes before the folder it made
let logFile = FileManager.default.homeDirectoryForCurrentUser.appendingPathComponent("Library/Logs/mate-app.log")

final class App: NSObject, NSApplicationDelegate, WKNavigationDelegate, WKUIDelegate, WKDownloadDelegate, WKScriptMessageHandlerWithReply {
  private let web: WKWebView
  private let window: NSWindow
  private var watching: [NSKeyValueObservation] = []
  private var server: Process?
  private var serverStdin: Pipe?  // its end is how the server learns the app is gone
  private var page: URL?
  private var place: String?  // where the person wants a workspace made
  private var served = ""  // the folder the server was started on
  private var links: [WKWebView] = []  // pages the page opened, until their address is known

  override init() {
    let config = WKWebViewConfiguration()
    config.preferences.isElementFullscreenEnabled = true
    config.preferences.javaScriptCanOpenWindowsAutomatically = true
    web = WKWebView(frame: .zero, configuration: config)
    window = NSWindow(
      contentRect: NSRect(x: 0, y: 0, width: 1320, height: 860),
      styleMask: [.titled, .closable, .miniaturizable, .resizable], backing: .buffered, defer: false)
    super.init()
    web.navigationDelegate = self
    web.uiDelegate = self
    web.configuration.userContentController.addScriptMessageHandler(self, contentWorld: .page, name: "mate")
    web.allowsMagnification = true
    web.isInspectable = true
    window.title = "mate"
    window.contentView = web
    window.minSize = NSSize(width: 420, height: 480)
    window.isReleasedWhenClosed = false
    window.titlebarAppearsTransparent = true
    window.tabbingMode = .disallowed
    window.center()
    window.setFrameAutosaveName("main")
    // The title bar takes the page's own colour, light or dark.
    watching.append(web.observe(\.themeColor) { [unowned self] _, _ in colour() })
    watching.append(web.observe(\.url) { [unowned self] _, _ in
      // A Crew closes, a Mate stays.
      if let path = web.url?.path, path.hasPrefix("/mate/mate.") { UserDefaults.standard.set(path, forKey: mateKey) }
    })
    watching.append(web.observe(\.title) { [unowned self] _, _ in
      window.title = (web.title ?? "").isEmpty ? "mate" : web.title!
    })
  }

  private func colour() {
    guard let colour = web.themeColor?.usingColorSpace(.sRGB) else { return }
    window.backgroundColor = colour
    window.appearance = NSAppearance(named: colour.brightnessComponent < 0.5 ? .darkAqua : .aqua)
  }

  func applicationDidFinishLaunching(_ note: Notification) {
    NSApp.mainMenu = menu()
    window.makeKeyAndOrderFront(nil)
    NSApp.activate()
    serve()
  }

  // Closing the window leaves the app in the Dock, a click there opens it.
  func applicationShouldTerminateAfterLastWindowClosed(_ app: NSApplication) -> Bool { false }

  func applicationShouldHandleReopen(_ app: NSApplication, hasVisibleWindows: Bool) -> Bool {
    window.makeKeyAndOrderFront(nil)
    return true
  }

  func applicationWillTerminate(_ note: Notification) { stop() }

  // MARK: the server

  // Where there is no workspace yet, the page makes one, in the folder named
  // here unless the person names another.
  private func workspace() -> String {
    if let place { return place }
    let home = FileManager.default.homeDirectoryForCurrentUser.appendingPathComponent("workspace").path
    guard let saved = UserDefaults.standard.string(forKey: workspaceKey), saved != home else { return home }
    if isWorkspace(saved) { return saved }
    if isWorkspace(home) { return home }
    // It had one, which is not there: on a disk that is not plugged in, say.
    let alert = NSAlert()
    alert.messageText = "Không thấy thư mục làm việc của mate"
    alert.informativeText = "\(saved)\nCó thể ổ đĩa chứa nó chưa được cắm, hoặc thư mục đã được chuyển đi."
    alert.addButton(withTitle: "Thử lại")
    alert.addButton(withTitle: "Chọn thư mục khác…")
    alert.addButton(withTitle: "Tạo mới")
    switch alert.runModal() {
    case .alertFirstButtonReturn: return workspace()
    case .alertSecondButtonReturn:
      _ = chooseWorkspace()
      return workspace()
    default:
      place = home
      return home
    }
  }

  private func isWorkspace(_ dir: String) -> Bool {
    FileManager.default.fileExists(atPath: dir + "/.mate/workspace.yaml")
  }

  private func chooseWorkspace() -> Bool {
    let panel = NSOpenPanel()
    panel.canChooseDirectories = true
    panel.canChooseFiles = false
    panel.canCreateDirectories = true
    panel.message = "Chọn thư mục làm việc của mate, hoặc một thư mục mới để mate tạo ở đó."
    panel.prompt = "Mở"
    guard panel.runModal() == .OK, let dir = panel.url?.path else { return false }
    if isWorkspace(dir) { UserDefaults.standard.set(dir, forKey: workspaceKey) }
    place = isWorkspace(dir) ? nil : dir
    return true
  }

  private func serve() {
    guard let resources = Bundle.main.resourceURL else { return NSApp.terminate(nil) }
    let dir = workspace()
    served = dir
    let server = Process()
    let input = Pipe()
    let output = Pipe()
    server.executableURL = resources.appendingPathComponent("mate")
    server.arguments = ["app", "--window", "--act", "--ui", resources.appendingPathComponent("ui").path, "--workspace", dir]
    // Started again, it takes the port it had: the page goes on where it was.
    if let port = page?.port { server.arguments! += ["--port", String(port)] }
    server.currentDirectoryURL = isWorkspace(dir) ? URL(fileURLWithPath: dir) : FileManager.default.homeDirectoryForCurrentUser
    server.standardInput = input
    server.standardOutput = output
    FileManager.default.createFile(atPath: logFile.path, contents: nil)
    server.standardError = FileHandle(forWritingAtPath: logFile.path) ?? FileHandle.nullDevice
    var said = ""
    output.fileHandleForReading.readabilityHandler = { [weak self] file in
      let data = file.availableData
      if data.isEmpty { file.readabilityHandler = nil }
      said += String(decoding: data, as: UTF8.self)
      while let end = said.firstIndex(of: "\n") {
        let line = String(said[..<end])
        said.removeSubrange(...end)
        if line.hasPrefix(madeWorkspace) {
          let dir = String(line.dropFirst(madeWorkspace.count))
          DispatchQueue.main.async { self?.made(dir) }
        } else if let url = line.split(separator: " ").first(where: { $0.hasPrefix("http://127.0.0.1:") }).flatMap({ URL(string: String($0)) }) {
          DispatchQueue.main.async { self?.open(url) }
        }
      }
    }
    let started = Date()
    server.terminationHandler = { [weak self] ended in
      DispatchQueue.main.async {
        guard let self, self.server === ended else { return }  // stopped, or replaced
        self.server = nil
        // One that served and fell over is started again, and the page finds
        // it by itself; one that cannot start says why.
        if Date().timeIntervalSince(started) > 10 { self.serve() } else { self.explain() }
      }
    }
    do {
      try server.run()
      self.server = server
      serverStdin = input
    } catch {
      try? "\(error.localizedDescription)\n".write(to: logFile, atomically: true, encoding: .utf8)
      explain()
    }
  }

  // The page made the workspace: the app opens there from now on.
  private func made(_ dir: String) {
    UserDefaults.standard.set(dir, forKey: workspaceKey)
    UserDefaults.standard.removeObject(forKey: mateKey)
    place = nil
  }

  private func stop() {
    server = nil
    try? serverStdin?.fileHandleForWriting.close()
    serverStdin = nil
  }

  private func open(_ url: URL) {
    if url == page { return }
    page = url
    // With no workspace there is no Mate to go back to.
    let last = isWorkspace(served) ? UserDefaults.standard.string(forKey: mateKey) ?? "/" : "/"
    web.load(URLRequest(url: URL(string: last, relativeTo: url)?.absoluteURL ?? url))
  }

  private func explain() {
    let alert = NSAlert()
    alert.messageText = "mate chưa mở được"
    let log = (try? String(contentsOf: logFile, encoding: .utf8)) ?? ""
    alert.informativeText = String(log.trimmingCharacters(in: .whitespacesAndNewlines).suffix(600))
    alert.addButton(withTitle: "Thử lại")
    alert.addButton(withTitle: "Chọn thư mục khác…")
    alert.addButton(withTitle: "Thoát")
    switch alert.runModal() {
    case .alertFirstButtonReturn: serve()
    case .alertSecondButtonReturn:
      _ = chooseWorkspace()
      serve()
    default: NSApp.terminate(nil)
    }
  }

  @objc func changeWorkspace() {
    guard chooseWorkspace() else { return }
    stop()
    page = nil
    UserDefaults.standard.removeObject(forKey: mateKey)
    serve()
  }

  @objc func reload() {
    if web.url == nil, let page { web.load(URLRequest(url: page)) } else { web.reload() }
  }
  @objc func zoomIn() { web.pageZoom = min(web.pageZoom * 1.1, 3) }
  @objc func zoomOut() { web.pageZoom = max(web.pageZoom / 1.1, 0.5) }
  @objc func zoomActual() { web.pageZoom = 1 }

  // MARK: links and downloads

  private func isPage(_ url: URL) -> Bool {
    url.scheme == page?.scheme && url.host == page?.host && url.port == page?.port
  }

  // An agent writes the links here, so only web and mail addresses leave the
  // app: another scheme would start whatever program claims it.
  private func openOutside(_ url: URL) {
    if ["http", "https", "mailto"].contains(url.scheme?.lowercased()) { NSWorkspace.shared.open(url) }
  }

  func webView(
    _ view: WKWebView, decidePolicyFor action: WKNavigationAction, decisionHandler: @escaping (WKNavigationActionPolicy) -> Void
  ) {
    guard let url = action.request.url else { return decisionHandler(.cancel) }
    if action.shouldPerformDownload { return decisionHandler(.download) }
    let own = ["about", "blob", "data"].contains(url.scheme)
    if view !== web {
      if own { return decisionHandler(.allow) }
      openOutside(url)
      links.removeAll { $0 === view }
      return decisionHandler(.cancel)
    }
    if own || isPage(url) || action.targetFrame?.isMainFrame == false { return decisionHandler(.allow) }
    openOutside(url)
    decisionHandler(.cancel)
  }

  // The page opens a link by opening an empty window and sending it on, so
  // it gets one that is never shown.
  func webView(
    _ view: WKWebView, createWebViewWith config: WKWebViewConfiguration, for action: WKNavigationAction, windowFeatures: WKWindowFeatures
  ) -> WKWebView? {
    let link = WKWebView(frame: .zero, configuration: config)
    link.navigationDelegate = self
    links.append(link)
    if links.count > 8 { links.removeFirst() }
    return link
  }

  func webViewWebContentProcessDidTerminate(_ view: WKWebView) { if view === web { reload() } }

  func webView(
    _ view: WKWebView, decidePolicyFor response: WKNavigationResponse, decisionHandler: @escaping (WKNavigationResponsePolicy) -> Void
  ) {
    let disposition = (response.response as? HTTPURLResponse)?.value(forHTTPHeaderField: "Content-Disposition") ?? ""
    decisionHandler(response.canShowMIMEType && !disposition.lowercased().hasPrefix("attachment") ? .allow : .download)
  }
  func webView(_ view: WKWebView, navigationAction: WKNavigationAction, didBecome download: WKDownload) { download.delegate = self }
  func webView(_ view: WKWebView, navigationResponse: WKNavigationResponse, didBecome download: WKDownload) { download.delegate = self }

  func download(
    _ download: WKDownload, decideDestinationUsing response: URLResponse, suggestedFilename name: String,
    completionHandler: @escaping (URL?) -> Void
  ) {
    // Asked where, rather than put in Downloads: macOS would hold the app up
    // for a permission to that folder.
    let panel = NSSavePanel()
    panel.nameFieldStringValue = name
    panel.beginSheetModal(for: window) { answer in
      guard answer == .OK, let file = panel.url else { return completionHandler(nil) }
      try? FileManager.default.removeItem(at: file)  // the panel asked whether to replace it
      completionHandler(file)
    }
  }
  func download(_ download: WKDownload, didFailWithError error: Error, resumeData: Data?) {
    if (error as NSError).code != NSURLErrorCancelled { say("Không tải được file", error.localizedDescription) }
  }

  // MARK: what the page asks of the app

  // A folder's path, which a page cannot pick: {ask: "folder", title: …}
  // answers the path, or null. Only the app's own page may ask, and not a
  // frame or a window it opened.
  func userContentController(
    _ controller: WKUserContentController, didReceive message: WKScriptMessage, replyHandler: @escaping (Any?, String?) -> Void
  ) {
    let from = message.frameInfo.securityOrigin
    guard message.webView === web, message.frameInfo.isMainFrame,
      from.protocol == page?.scheme, from.host == page?.host, from.port == page?.port,
      let ask = message.body as? [String: Any], ask["ask"] as? String == "folder"
    else { return replyHandler(nil, "mate.app does not do that") }
    let panel = NSOpenPanel()
    panel.canChooseDirectories = true
    panel.canChooseFiles = false
    panel.canCreateDirectories = true
    panel.message = ask["title"] as? String ?? ""
    panel.prompt = "Chọn"
    panel.beginSheetModal(for: window) { answer in
      replyHandler(answer == .OK ? panel.url?.path ?? NSNull() : NSNull(), nil)
    }
  }

  // MARK: what a browser asks for the page

  // The files of an <input type=file>, which WebKit leaves to the app.
  func webView(
    _ view: WKWebView, runOpenPanelWith parameters: WKOpenPanelParameters, initiatedByFrame frame: WKFrameInfo,
    completionHandler: @escaping ([URL]?) -> Void
  ) {
    let panel = NSOpenPanel()
    panel.allowsMultipleSelection = parameters.allowsMultipleSelection
    panel.canChooseDirectories = parameters.allowsDirectories
    panel.prompt = "Chọn"
    panel.beginSheetModal(for: window) { completionHandler($0 == .OK ? panel.urls : nil) }
  }
  private func say(_ title: String, _ text: String) {
    let alert = NSAlert()
    alert.messageText = title
    alert.informativeText = text
    alert.beginSheetModal(for: window)
  }
  func webView(
    _ view: WKWebView, runJavaScriptAlertPanelWithMessage message: String, initiatedByFrame frame: WKFrameInfo,
    completionHandler: @escaping () -> Void
  ) {
    let alert = NSAlert()
    alert.messageText = message
    alert.beginSheetModal(for: window) { _ in completionHandler() }
  }
  func webView(
    _ view: WKWebView, runJavaScriptConfirmPanelWithMessage message: String, initiatedByFrame frame: WKFrameInfo,
    completionHandler: @escaping (Bool) -> Void
  ) {
    let alert = NSAlert()
    alert.messageText = message
    alert.addButton(withTitle: "Đồng ý")
    alert.addButton(withTitle: "Huỷ")
    alert.beginSheetModal(for: window) { completionHandler($0 == .alertFirstButtonReturn) }
  }
  func webView(
    _ view: WKWebView, requestMediaCapturePermissionFor origin: WKSecurityOrigin, initiatedByFrame frame: WKFrameInfo,
    type: WKMediaCaptureType, decisionHandler: @escaping (WKPermissionDecision) -> Void
  ) { decisionHandler(.deny) }

  // MARK: the menu, which also gives the page copy and paste

  private func menu() -> NSMenu {
    let bar = NSMenu()
    func add(_ title: String, _ items: [NSMenuItem]) -> NSMenu {
      let menu = NSMenu(title: title)
      menu.items = items
      let top = NSMenuItem()
      top.submenu = menu
      bar.addItem(top)
      return menu
    }
    func item(_ title: String, _ action: Selector, _ key: String = "", _ mask: NSEvent.ModifierFlags = .command, mine: Bool = false) -> NSMenuItem {
      let item = NSMenuItem(title: title, action: action, keyEquivalent: key)
      item.keyEquivalentModifierMask = mask
      if mine { item.target = self }
      return item
    }
    _ = add("mate", [
      item("Giới thiệu mate", #selector(NSApplication.orderFrontStandardAboutPanel(_:))),
      .separator(),
      item("Đổi thư mục làm việc…", #selector(changeWorkspace), mine: true),
      .separator(),
      item("Ẩn mate", #selector(NSApplication.hide(_:)), "h"),
      item("Ẩn app khác", #selector(NSApplication.hideOtherApplications(_:)), "h", [.command, .option]),
      .separator(),
      item("Thoát mate", #selector(NSApplication.terminate(_:)), "q"),
    ])
    _ = add("Sửa", [
      item("Hoàn tác", Selector(("undo:")), "z"),
      item("Làm lại", Selector(("redo:")), "z", [.command, .shift]),
      .separator(),
      item("Cắt", #selector(NSText.cut(_:)), "x"),
      item("Sao chép", #selector(NSText.copy(_:)), "c"),
      item("Dán", #selector(NSText.paste(_:)), "v"),
      item("Dán không định dạng", #selector(NSTextView.pasteAsPlainText(_:)), "v", [.command, .shift]),
      item("Chọn tất cả", #selector(NSText.selectAll(_:)), "a"),
    ])
    _ = add("Xem", [
      item("Tải lại trang", #selector(reload), "r", mine: true),
      .separator(),
      item("Phóng to", #selector(zoomIn), "=", mine: true),
      item("Thu nhỏ", #selector(zoomOut), "-", mine: true),
      item("Cỡ thật", #selector(zoomActual), "0", mine: true),
      .separator(),
      item("Toàn màn hình", #selector(NSWindow.toggleFullScreen(_:)), "f", [.command, .control]),
    ])
    NSApp.windowsMenu = add("Cửa sổ", [
      item("Thu nhỏ xuống Dock", #selector(NSWindow.performMiniaturize(_:)), "m"),
      item("Đóng cửa sổ", #selector(NSWindow.performClose(_:)), "w"),
    ])
    return bar
  }
}

let app = App()
NSApplication.shared.delegate = app
NSApplication.shared.setActivationPolicy(.regular)
NSApplication.shared.run()
