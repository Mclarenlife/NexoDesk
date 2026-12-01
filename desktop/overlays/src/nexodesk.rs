//! Private client profile, installed before any configuration or IPC is opened.
//! This is compiled into our fork; it does not use the upstream Pro generator.
use hbb_common::config;
use std::sync::Once;

const APP_NAME: &str = "NexoDesk";
const RENDEZVOUS_HOST: &str = "47.106.192.155";
const SERVER_KEY: &str = "RBxRq25v8bVO4sTNT5khxmtp7NpvDKjL+XXlMfaSm8c=";

/// External Pro custom.txt profiles belong to a different distribution. This
/// fork opts out of loading them; it does not accept unsigned profiles or turn
/// on the upstream Pro/custom-client feature flags.
pub fn owns_configuration() -> bool {
    true
}

pub fn configure() {
    static PROFILE: Once = Once::new();
    PROFILE.call_once(|| {
        *config::APP_NAME.write().unwrap() = APP_NAME.to_owned();
        *config::PROD_RENDEZVOUS_SERVER.write().unwrap() = RENDEZVOUS_HOST.to_owned();
        #[cfg(target_os = "macos")]
        {
            *config::ORG.write().unwrap() = "site.mclary".to_owned();
        }
        let mut settings = config::OVERWRITE_SETTINGS.write().unwrap();
        for (key, value) in [
            ("custom-rendezvous-server", RENDEZVOUS_HOST),
            ("relay-server", RENDEZVOUS_HOST),
            ("key", SERVER_KEY),
            ("api-server", ""),
            ("allow-auto-update", "N"),
        ] {
            settings.insert(key.to_owned(), value.to_owned());
        }
        // The NexoDesk distribution owns updates and installation. Launching an
        // upstream setup path must not replace the private client with RustDesk.
        let mut hard = config::HARD_SETTINGS.write().unwrap();
        for key in ["disable-installation", "disable-account", "disable-ab"] {
            hard.insert(key.to_owned(), "Y".to_owned());
        }
    });
}

#[cfg(test)]
mod tests {
    #[test]
    fn profile_is_private_and_separate() {
        super::configure();
        assert_eq!(hbb_common::config::APP_NAME.read().unwrap().as_str(), "NexoDesk");
        assert_eq!(hbb_common::config::Config::get_option("custom-rendezvous-server"), "47.106.192.155");
        assert_eq!(hbb_common::config::Config::get_option("key"), super::SERVER_KEY);
        assert!(hbb_common::config::Config::get_option("api-server").is_empty());
    }
}
