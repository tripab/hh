import SwiftUI

@main
struct HHApp: App {
    @StateObject private var model = Model()

    var body: some Scene {
        WindowGroup("HH — heavy hitters") {
            ContentView()
                .environmentObject(model)
                .frame(minWidth: 720, minHeight: 420)
        }
    }
}
