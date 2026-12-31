import Foundation
import SwiftUI
import UIKit
import Krkrgo

enum Localization {
    enum Key: String {
        case operationFailed = "operation_failed"
        case unknownError = "unknown_error"
        case actionOK = "action_ok"
        case actionCancel = "action_cancel"
        case launcherStartLibrary = "launcher_start_library"
        case launcherDescription = "launcher_description"
        case actionOpening = "action_opening"
        case actionChooseProjectFolder = "action_choose_project_folder"
        case launcherLibrary = "launcher_library"
        case projectStatusFolder = "project_status_folder"
        case actionLaunch = "action_launch"
        case errorInvalidProjectFolder = "error_invalid_project_folder"
        case errorMissingProjectEntryPoint = "error_missing_project_entry_point"
        case errorStaleProjectFolder = "error_stale_project_folder"
        case projectDefaultName = "project_default_name"
    }

    static func text(_ key: Key) -> String {
        NSLocalizedString(key.rawValue, comment: "")
    }
}

struct ProjectEntry: Identifiable, Codable, Equatable {
    let id: UUID
    var name: String
    var bookmark: Data
}

final class ProjectCatalog: ObservableObject {
    @Published private(set) var projects: [ProjectEntry] = []

    private let defaults: UserDefaults
    private let storageKey = "project_catalog"

    init(defaults: UserDefaults = .standard) {
        self.defaults = defaults
        load()
    }

    @discardableResult
    func add(name: String, bookmark: Data) -> ProjectEntry {
        projects.removeAll { $0.bookmark == bookmark }
        let entry = ProjectEntry(id: UUID(), name: name, bookmark: bookmark)
        projects.append(entry)
        persist()
        return entry
    }

    private func load() {
        guard let data = defaults.data(forKey: storageKey) else {
            return
        }
        projects = (try? JSONDecoder().decode([ProjectEntry].self, from: data)) ?? []
    }

    private func persist() {
        guard let data = try? JSONEncoder().encode(projects) else {
            return
        }
        defaults.set(data, forKey: storageKey)
    }
}

struct ImportedProject {
    let name: String
    let bookmark: Data
}

enum ProjectImportError: LocalizedError {
    case invalidFolder
    case missingEntryPoint
    case staleBookmark

    var errorDescription: String? {
        switch self {
        case .invalidFolder:
            return Localization.text(.errorInvalidProjectFolder)
        case .missingEntryPoint:
            return Localization.text(.errorMissingProjectEntryPoint)
        case .staleBookmark:
            return Localization.text(.errorStaleProjectFolder)
        }
    }
}

enum ProjectImporter {
    static func importProject(from url: URL) throws -> ImportedProject {
        let scoped = url.startAccessingSecurityScopedResource()
        defer {
            if scoped {
                url.stopAccessingSecurityScopedResource()
            }
        }

        var isDirectory: ObjCBool = false
        guard FileManager.default.fileExists(atPath: url.path, isDirectory: &isDirectory), isDirectory.boolValue else {
            throw ProjectImportError.invalidFolder
        }
        guard hasEntryPoint(url) else {
            throw ProjectImportError.missingEntryPoint
        }
        let bookmark = try url.bookmarkData(
            options: [],
            includingResourceValuesForKeys: nil,
            relativeTo: nil,
        )
        let name = url.lastPathComponent.isEmpty ? Localization.text(.projectDefaultName) : url.lastPathComponent
        return ImportedProject(name: name, bookmark: bookmark)
    }

    private static func hasEntryPoint(_ root: URL) -> Bool {
        let fileManager = FileManager.default
        let startup = root.appendingPathComponent("startup.tjs")
        if fileManager.fileExists(atPath: startup.path) {
            return true
        }

        let dataStartup = root.appendingPathComponent("data/startup.tjs")
        if fileManager.fileExists(atPath: dataStartup.path) {
            return true
        }

        guard let enumerator = fileManager.enumerator(
            at: root,
            includingPropertiesForKeys: [.isDirectoryKey, .isRegularFileKey],
            options: [.skipsHiddenFiles],
        ) else {
            return false
        }
        for case let candidate as URL in enumerator {
            if candidate.pathExtension.caseInsensitiveCompare("xp3") == .orderedSame {
                return true
            }
        }
        return false
    }
}

final class GameHost: ObservableObject {
    @Published private(set) var isActive = false

    private var storage: SecurityScopedStorage?
    private var viewController: KrkrgoEbitenViewController?

    static func prepare(_ project: ProjectEntry) throws -> SecurityScopedStorage {
        let nextStorage = try SecurityScopedStorage(bookmark: project.bookmark)
        try nextStorage.start()
        do {
            var openError: NSError?
            guard KrkrgoOpenGameWithContentURI(
                nextStorage.root.absoluteString,
                nextStorage,
                "",
                &openError,
            ) else {
                throw openError ?? CocoaError(.fileReadUnknown)
            }
        } catch {
            nextStorage.close()
            throw error
        }
        return nextStorage
    }

    func install(_ prepared: SecurityScopedStorage, active: Bool) {
        storage = prepared
        if active { resume() }
    }

    func attach(_ viewController: KrkrgoEbitenViewController) {
        self.viewController = viewController
        if isActive {
            viewController.resumeGame()
        } else {
            viewController.suspendGame()
        }
    }

    func makeViewController() -> KrkrgoEbitenViewController {
        if let viewController {
            return viewController
        }
        let viewController = KrkrgoEbitenViewController(nibName: nil, bundle: nil)
        self.viewController = viewController
        return viewController
    }

    func detach(_ viewController: KrkrgoEbitenViewController) {
        if self.viewController === viewController {
            self.viewController = nil
        }
    }

    func pause() {
        guard storage != nil else {
            return
        }
        isActive = false
        viewController?.suspendGame()
        KrkrgoPauseGame()
    }

    func resume() {
        guard storage != nil else {
            return
        }
        isActive = true
        KrkrgoResumeGame()
        viewController?.resumeGame()
    }

    func close() {
        guard let storage else { return }
        isActive = false
        viewController?.suspendGame()
        viewController = nil
        KrkrgoCloseGame()
        storage.close()
        self.storage = nil
    }

    deinit {
        if let storage {
            viewController?.suspendGame()
            KrkrgoCloseGame()
            storage.close()
        }
    }
}

final class AppState: ObservableObject {
    @Published var gameVisible = false
    @Published var isPickingFolder = false
    @Published var isImporting = false
    @Published private(set) var launchingProjectID: UUID?
    @Published var errorMessage: String?

    let catalog = ProjectCatalog()
    let gameHost = GameHost()
    private let launchQueue = DispatchQueue(label: "krkrgo.game-startup", qos: .userInitiated)
    private var launchTicket: UUID?
    private var foreground = UIApplication.shared.applicationState == .active

    func beginFolderSelection() {
        isPickingFolder = true
    }

    func importFolder(_ url: URL) {
        isImporting = true
        DispatchQueue.global(qos: .userInitiated).async { [weak self] in
            let result = Result { try ProjectImporter.importProject(from: url) }
            DispatchQueue.main.async {
                guard let self else { return }
                self.isImporting = false
                switch result {
                case .success(let imported):
                    self.catalog.add(name: imported.name, bookmark: imported.bookmark)
                case .failure(let error):
                    self.errorMessage = error.localizedDescription
                }
            }
        }
    }

    func launch(_ project: ProjectEntry) {
        guard !gameVisible else { return }
        let ticket = UUID()
        launchTicket = ticket
        launchingProjectID = project.id
        launchQueue.async { [weak self] in
            guard DispatchQueue.main.sync(execute: { self?.launchTicket == ticket }) else { return }
            let result = Result { try GameHost.prepare(project) }
            // Keep the acceptance and any discarded session cleanup ordered
            // before the next job can install another Go session.
            let accepted = DispatchQueue.main.sync {
                guard let self, self.launchTicket == ticket else { return false }
                self.cancelLaunch()
                switch result {
                case .success(let storage):
                    self.gameHost.install(storage, active: self.foreground)
                    self.gameVisible = true
                    OrientationController.setLandscape()
                case .failure(let error):
                    self.errorMessage = error.localizedDescription
                }
                return true
            }
            if !accepted, case .success(let storage) = result {
                KrkrgoCloseGame()
                storage.close()
            }
        }
    }

    func cancelLaunch() {
        launchTicket = nil
        launchingProjectID = nil
    }

    func closeGame() {
        gameHost.close()
        gameVisible = false
        OrientationController.setPortrait()
    }

    func pollGameExit() {
        guard gameVisible, KrkrgoGameExitRequested() else {
            return
        }
        closeGame()
    }

    func applicationDidBecomeActive() {
        foreground = true
        pollGameExit()
        if gameVisible {
            gameHost.resume()
        }
    }

    func applicationWillResignActive() {
        foreground = false
        if gameVisible {
            gameHost.pause()
        }
    }
}

enum OrientationController {
    static func setLandscape() {
        request(.landscape)
    }

    static func setPortrait() {
        request(.portrait)
    }

    private static func request(_ mask: UIInterfaceOrientationMask) {
        if #available(iOS 16.0, *) {
            for case let scene as UIWindowScene in UIApplication.shared.connectedScenes {
                scene.requestGeometryUpdate(.iOS(interfaceOrientations: mask))
            }
        } else {
            let orientation: UIInterfaceOrientation = mask == .portrait ? .portrait : .landscapeRight
            UIDevice.current.setValue(orientation.rawValue, forKey: "orientation")
            UIViewController.attemptRotationToDeviceOrientation()
        }
    }
}
