// Ed25519 login keys (public-key login, docs/CONTRACT.md §8.1 / §8.3).
//
// The key pair lives in `<installDir>/data/auth-key.json` (falls back to
// %APPDATA%/CrewPlatform/client when the install dir is read-only). Only the public
// key ever leaves the machine: the server issues a challenge and the client signs
// `crew-key-login-v1\n<username>\n<challengeId>\n<nonce>` with Ed25519.
use crate::settings;
use base64::engine::general_purpose::{STANDARD, STANDARD_NO_PAD};
use base64::Engine as _;
use ed25519_dalek::{Signature, Signer, SigningKey, Verifier, VerifyingKey};
use rand::rngs::OsRng;
use rand::RngCore;
use serde::{Deserialize, Serialize};
use std::fs;
use std::path::Path;

pub const ALGORITHM: &str = "ed25519";
pub const SIGNING_CONTEXT: &str = "crew-key-login-v1";

#[derive(Debug, Clone, Serialize)]
#[serde(rename_all = "camelCase")]
pub struct AuthKeyStatus {
    pub has_key: bool,
    pub public_key: String,
    pub algorithm: String,
}

#[derive(Debug, Clone, Serialize)]
#[serde(rename_all = "camelCase")]
pub struct AuthKeyInfo {
    pub public_key: String,
    pub algorithm: String,
}

#[derive(Debug, Clone, Serialize)]
#[serde(rename_all = "camelCase")]
pub struct SignatureResult {
    pub signature: String,
}

#[derive(Debug, Clone, Serialize, Deserialize, Default)]
#[serde(rename_all = "camelCase", default)]
struct AuthKeyFile {
    version: u32,
    algorithm: String,
    private_key: String,
    public_key: String,
    created_at_ms: u64,
}

/// Exact byte string that gets signed for public-key login (contract §8.1):
/// `crew-key-login-v1\n<username>\n<challengeId>\n<nonce>`.
pub fn signing_message(username: &str, challenge_id: &str, nonce: &str) -> String {
    format!("{SIGNING_CONTEXT}\n{username}\n{challenge_id}\n{nonce}")
}

fn decode_key32(value: &str) -> Result<[u8; 32], String> {
    let v = value.trim();
    if v.is_empty() {
        return Err("密钥为空".to_string());
    }
    let bytes = STANDARD
        .decode(v)
        .or_else(|_| STANDARD_NO_PAD.decode(v))
        .map_err(|_| "密钥不是合法的 Base64".to_string())?;
    if bytes.len() != 32 {
        return Err(format!("密钥长度不正确：解码后 {} 字节，需要 32 字节", bytes.len()));
    }
    let mut out = [0u8; 32];
    out.copy_from_slice(&bytes);
    Ok(out)
}

#[cfg(unix)]
fn restrict_permissions(path: &Path) {
    use std::os::unix::fs::PermissionsExt;
    let _ = fs::set_permissions(path, fs::Permissions::from_mode(0o600));
}

#[cfg(not(unix))]
fn restrict_permissions(_path: &Path) {}

fn load_key() -> Option<SigningKey> {
    let text = fs::read_to_string(settings::auth_key_path()).ok()?;
    let file: AuthKeyFile = serde_json::from_str(&text).ok()?;
    let bytes = decode_key32(&file.private_key).ok()?;
    Some(SigningKey::from_bytes(&bytes))
}

fn public_key_b64(key: &SigningKey) -> String {
    STANDARD.encode(key.verifying_key().to_bytes())
}

fn save_key(key: &SigningKey) -> Result<(), String> {
    let dir = settings::data_dir();
    fs::create_dir_all(&dir).map_err(|e| format!("无法创建数据目录 {}：{e}", dir.display()))?;
    let file = AuthKeyFile {
        version: 1,
        algorithm: ALGORITHM.to_string(),
        private_key: STANDARD.encode(key.to_bytes()),
        public_key: public_key_b64(key),
        created_at_ms: settings::now_ms(),
    };
    let text = serde_json::to_string_pretty(&file).map_err(|e| format!("序列化登录密钥失败：{e}"))?;
    let path = settings::auth_key_path();
    let tmp = path.with_extension("json.tmp");
    fs::write(&tmp, text.as_bytes()).map_err(|e| format!("写入登录密钥失败 {}：{e}", tmp.display()))?;
    restrict_permissions(&tmp);
    if fs::rename(&tmp, &path).is_err() {
        fs::write(&path, text.as_bytes()).map_err(|e| format!("写入登录密钥失败 {}：{e}", path.display()))?;
        let _ = fs::remove_file(&tmp);
    }
    restrict_permissions(&path);
    Ok(())
}

pub fn status() -> Result<AuthKeyStatus, String> {
    match load_key() {
        Some(key) => Ok(AuthKeyStatus {
            has_key: true,
            public_key: public_key_b64(&key),
            algorithm: ALGORITHM.to_string(),
        }),
        None => Ok(AuthKeyStatus {
            has_key: false,
            public_key: String::new(),
            algorithm: ALGORITHM.to_string(),
        }),
    }
}

/// Generate a new Ed25519 key pair. Refuses to overwrite an existing key unless `force`.
pub fn generate(force: bool) -> Result<AuthKeyInfo, String> {
    if !force && settings::auth_key_path().is_file() {
        return Err("已存在登录密钥（key_exists）。如需替换请使用「重新生成」。".to_string());
    }
    let mut bytes = [0u8; 32];
    OsRng.fill_bytes(&mut bytes);
    let key = SigningKey::from_bytes(&bytes);
    save_key(&key)?;
    Ok(AuthKeyInfo {
        public_key: public_key_b64(&key),
        algorithm: ALGORITHM.to_string(),
    })
}

/// Import an existing Ed25519 private key (standard or unpadded Base64 of 32 bytes).
pub fn import(private_key: &str) -> Result<AuthKeyInfo, String> {
    let bytes = decode_key32(private_key).map_err(|e| format!("私钥格式不正确：{e}"))?;
    let key = SigningKey::from_bytes(&bytes);
    save_key(&key)?;
    Ok(AuthKeyInfo {
        public_key: public_key_b64(&key),
        algorithm: ALGORITHM.to_string(),
    })
}

/// Sign the login challenge with the local key.
pub fn sign_challenge(username: &str, challenge_id: &str, nonce: &str) -> Result<SignatureResult, String> {
    let username = username.trim();
    let challenge_id = challenge_id.trim();
    let nonce = nonce.trim();
    if username.is_empty() || challenge_id.is_empty() || nonce.is_empty() {
        return Err("签名参数不完整：需要 username、challengeId、nonce".to_string());
    }
    let key = load_key().ok_or_else(|| {
        "本机还没有登录密钥（key_missing）。请先在密钥登录页生成登录密钥，或导入已有密钥。".to_string()
    })?;
    let message = signing_message(username, challenge_id, nonce);
    let sig: Signature = key.sign(message.as_bytes());
    Ok(SignatureResult {
        signature: STANDARD.encode(sig.to_bytes()),
    })
}

/// Verify a signature produced by `sign_challenge` (used by selftest / diagnostics).
pub fn verify(public_key: &str, username: &str, challenge_id: &str, nonce: &str, signature_b64: &str) -> Result<bool, String> {
    let pk_bytes = decode_key32(public_key)?;
    let pk = VerifyingKey::from_bytes(&pk_bytes).map_err(|e| format!("公钥无效：{e}"))?;
    let sig_bytes = STANDARD
        .decode(signature_b64.trim())
        .map_err(|_| "签名不是合法的 Base64".to_string())?;
    let sig_arr: [u8; 64] = sig_bytes
        .as_slice()
        .try_into()
        .map_err(|_| "签名长度不正确（需要 64 字节）".to_string())?;
    let sig = Signature::from_bytes(&sig_arr);
    let message = signing_message(username, challenge_id, nonce);
    Ok(pk.verify(message.as_bytes(), &sig).is_ok())
}
