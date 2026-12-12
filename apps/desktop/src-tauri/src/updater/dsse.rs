// Copyright 2024 The Kubetail Authors
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

//! DSSE v1, the Dead Simple Signing Envelope
//! (<https://github.com/secure-systems-lab/dsse/blob/master/protocol.md>): its
//! JSON envelope and its multi-signature verification, with every trusted key
//! required. `scripts/lib/dsse.sh` is the signer's side.

use aws_lc_rs::signature::{UnparsedPublicKey, VerificationAlgorithm};
use base64::prelude::*;
use serde::Deserialize;

/// A key the verifier trusts.
pub struct Key<'a> {
    /// What a signature's `keyid` calls the key.
    pub keyid: String,
    pub algorithm: &'static dyn VerificationAlgorithm,
    pub public_key: &'a [u8],
}

/// A payload every trusted key has signed, with its type.
#[derive(Debug, PartialEq)]
pub struct Verified {
    pub payload_type: String,
    pub payload: Vec<u8>,
}

#[derive(Debug, PartialEq, thiserror::Error)]
pub enum Error {
    #[error("the envelope is malformed")]
    Malformed,
    #[error("the envelope is not signed by every trusted key")]
    Unverified,
}

#[derive(Deserialize)]
#[serde(rename_all = "camelCase")]
struct Envelope {
    payload: String,
    payload_type: String,
    signatures: Vec<Signature>,
}

#[derive(Deserialize)]
struct Signature {
    #[serde(default)]
    keyid: String,
    sig: String,
}

/// Returns the envelope's payload and type once each of `keys` has verified a
/// signature over them. As DSSE says, an envelope with a payload or a
/// signature that is not base64 is malformed, and a signature no key verifies
/// is skipped.
/// `keyid` is an unauthenticated hint: a signature is tried against the key it
/// names, or against every key when it names none. The caller checks the
/// payload type before it parses the payload.
pub fn verify(envelope: &[u8], keys: &[Key]) -> Result<Verified, Error> {
    let envelope: Envelope = serde_json::from_slice(envelope).map_err(|_| Error::Malformed)?;
    let payload = decode(&envelope.payload)?;
    let signatures = envelope
        .signatures
        .iter()
        .map(|signature| Ok((signature.keyid.as_str(), decode(&signature.sig)?)))
        .collect::<Result<Vec<_>, Error>>()?;

    let signed = pae(&envelope.payload_type, &payload);
    let accepted = |key: &Key| {
        signatures.iter().any(|(keyid, sig)| {
            (keyid.is_empty() || *keyid == key.keyid)
                && UnparsedPublicKey::new(key.algorithm, key.public_key)
                    .verify(&signed, sig)
                    .is_ok()
        })
    };
    if keys.is_empty() || !keys.iter().all(accepted) {
        return Err(Error::Unverified);
    }
    Ok(Verified {
        payload_type: envelope.payload_type,
        payload,
    })
}

/// DSSE's pre-authentication encoding: the bytes each signature is over.
fn pae(payload_type: &str, payload: &[u8]) -> Vec<u8> {
    let mut signed = format!(
        "DSSEv1 {} {payload_type} {} ",
        payload_type.len(),
        payload.len()
    )
    .into_bytes();
    signed.extend_from_slice(payload);
    signed
}

/// Decodes padded base64 in either alphabet, as DSSE requires of a verifier.
fn decode(text: &str) -> Result<Vec<u8>, Error> {
    BASE64_STANDARD
        .decode(text)
        .or_else(|_| BASE64_URL_SAFE.decode(text))
        .map_err(|_| Error::Malformed)
}

#[cfg(test)]
mod tests {
    use aws_lc_rs::rand::SystemRandom;
    use aws_lc_rs::signature::{
        EcdsaKeyPair, KeyPair, ECDSA_P384_SHA384_ASN1, ECDSA_P384_SHA384_ASN1_SIGNING,
    };
    use serde_json::{json, Value};

    use super::*;

    const TYPE: &str = "application/vnd.example+json";
    const PAYLOAD: &[u8] = b"{\"hello\":\"world\"}";

    /// A signer and the name its key goes by.
    struct Signer(&'static str, EcdsaKeyPair);

    impl Signer {
        fn new(keyid: &'static str) -> Self {
            Self(
                keyid,
                EcdsaKeyPair::generate(&ECDSA_P384_SHA384_ASN1_SIGNING).unwrap(),
            )
        }

        fn key(&self) -> Key<'_> {
            Key {
                keyid: self.0.into(),
                algorithm: &ECDSA_P384_SHA384_ASN1,
                public_key: self.1.public_key().as_ref(),
            }
        }

        /// The signer's entry in an envelope's `signatures`, over the payload.
        fn signature(&self) -> Value {
            let sig = self.1.sign(&SystemRandom::new(), &pae(TYPE, PAYLOAD));
            json!({"keyid": self.0, "sig": BASE64_STANDARD.encode(sig.unwrap())})
        }
    }

    fn envelope(signatures: &[Value]) -> Value {
        json!({
            "payloadType": TYPE,
            "payload": BASE64_STANDARD.encode(PAYLOAD),
            "signatures": signatures,
        })
    }

    fn check(envelope: &Value, keys: &[Key]) -> Result<Verified, Error> {
        verify(&serde_json::to_vec(envelope).unwrap(), keys)
    }

    /// The specification's own vector.
    #[test]
    fn pae_encodes_the_specifications_example() {
        assert_eq!(
            pae("http://example.com/HelloWorld", b"hello world"),
            b"DSSEv1 29 http://example.com/HelloWorld 11 hello world"
        );
        assert_eq!(pae("é", b""), "DSSEv1 2 é 0 ".as_bytes());
    }

    #[test]
    fn an_envelope_every_key_signed_verifies_in_either_order() {
        let (a, b) = (Signer::new("a"), Signer::new("b"));
        let keys = [a.key(), b.key()];
        for signatures in [
            [a.signature(), b.signature()],
            [b.signature(), a.signature()],
        ] {
            assert_eq!(
                check(&envelope(&signatures), &keys).unwrap(),
                Verified {
                    payload_type: TYPE.into(),
                    payload: PAYLOAD.into()
                }
            );
        }
    }

    #[test]
    fn verify_refuses_an_envelope_a_trusted_key_did_not_sign() {
        let (a, b) = (Signer::new("a"), Signer::new("b"));
        let keys = [a.key(), b.key()];
        for signatures in [
            vec![],
            vec![a.signature()],
            vec![b.signature()],
            // One key's signature counts once, however often it comes.
            vec![a.signature(), a.signature()],
        ] {
            assert_eq!(
                check(&envelope(&signatures), &keys).unwrap_err(),
                Error::Unverified
            );
        }
        assert_eq!(
            check(&envelope(&[a.signature()]), &[]).unwrap_err(),
            Error::Unverified
        );
    }

    #[test]
    fn verify_refuses_a_payload_or_type_changed_after_signing() {
        let a = Signer::new("a");
        let mut payload = envelope(&[a.signature()]);
        payload["payload"] = BASE64_STANDARD.encode(b"{\"hello\":\"there\"}").into();
        let mut payload_type = envelope(&[a.signature()]);
        payload_type["payloadType"] = "application/vnd.other+json".into();
        for changed in [payload, payload_type] {
            assert_eq!(check(&changed, &[a.key()]).unwrap_err(), Error::Unverified);
        }
    }

    #[test]
    fn a_signature_no_trusted_key_made_is_skipped() {
        let (a, b, other) = (Signer::new("a"), Signer::new("b"), Signer::new("other"));
        let mut junk = other.signature();
        junk["keyid"] = "a".into();
        let signatures = [other.signature(), junk, a.signature(), b.signature()];
        assert!(check(&envelope(&signatures), &[a.key(), b.key()]).is_ok());
    }

    /// `keyid` only narrows the keys a signature is tried against.
    #[test]
    fn keyid_is_a_hint() {
        let (a, b) = (Signer::new("a"), Signer::new("b"));
        let keys = [a.key(), b.key()];

        for unnamed in [json!(""), Value::Null] {
            let mut signatures = [a.signature(), b.signature()];
            for signature in &mut signatures {
                if unnamed.is_null() {
                    signature.as_object_mut().unwrap().remove("keyid");
                } else {
                    signature["keyid"] = unnamed.clone();
                }
            }
            assert!(check(&envelope(&signatures), &keys).is_ok(), "{unnamed}");
        }

        // A signature is not tried against a key its keyid does not name.
        let mut misnamed = a.signature();
        misnamed["keyid"] = "b".into();
        assert_eq!(
            check(&envelope(&[misnamed, b.signature()]), &keys).unwrap_err(),
            Error::Unverified
        );

        // A trusted name on another key's signature verifies nothing.
        let mut forged = Signer::new("other").signature();
        forged["keyid"] = "a".into();
        assert_eq!(
            check(&envelope(&[forged, b.signature()]), &keys).unwrap_err(),
            Error::Unverified
        );
    }

    #[test]
    fn an_envelope_in_url_safe_base64_verifies() {
        let a = Signer::new("a");
        let key = [a.key()];
        // A payload and a signature whose base64 differs between the alphabets.
        let mut url_safe = std::iter::repeat_with(|| envelope(&[a.signature()]))
            .find(|found| {
                let sig = found["signatures"][0]["sig"].as_str().unwrap();
                sig.contains(['+', '/'])
            })
            .unwrap();
        for pointer in ["/payload", "/signatures/0/sig"] {
            let field = url_safe.pointer_mut(pointer).unwrap();
            *field = field
                .as_str()
                .unwrap()
                .replace('+', "-")
                .replace('/', "_")
                .into();
        }
        assert!(check(&url_safe, &key).is_ok());
    }

    #[test]
    fn verify_refuses_a_malformed_envelope() {
        let a = Signer::new("a");
        let key = [a.key()];
        for bad in [&b"not json"[..], b"[]", b"{}"] {
            assert_eq!(verify(bad, &key).unwrap_err(), Error::Malformed);
        }
        let mut not_base64 = envelope(&[a.signature()]);
        not_base64["payload"] = "not base64!".into();
        assert_eq!(check(&not_base64, &key).unwrap_err(), Error::Malformed);
        // A signature that does not decode spoils the envelope, even beside
        // one that verifies.
        for sig in ["not base64!", "abc"] {
            let bad = envelope(&[a.signature(), json!({"keyid": "a", "sig": sig})]);
            assert_eq!(check(&bad, &key).unwrap_err(), Error::Malformed, "{sig}");
        }
        for field in ["payload", "payloadType", "signatures"] {
            let mut absent = envelope(&[a.signature()]);
            absent.as_object_mut().unwrap().remove(field);
            assert_eq!(
                check(&absent, &key).unwrap_err(),
                Error::Malformed,
                "{field}"
            );
        }
    }

    /// DSSE has a consumer ignore fields it does not know.
    #[test]
    fn an_unknown_field_is_ignored() {
        let a = Signer::new("a");
        let mut extended = envelope(&[a.signature()]);
        extended["later"] = true.into();
        extended["signatures"][0]["later"] = true.into();
        assert!(check(&extended, &[a.key()]).is_ok());
    }
}
