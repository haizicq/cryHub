declare module 'libsodium-wrappers-sumo' {
  interface SodiumKeyPair {
    keyType?: string;
    privateKey: Uint8Array;
    publicKey: Uint8Array;
  }
  interface SodiumApi {
    ready: Promise<void>;
    randombytes_buf(length: number): Uint8Array;
    crypto_aead_xchacha20poly1305_ietf_encrypt(
      message: Uint8Array,
      additionalData: Uint8Array | null,
      secretNonce: Uint8Array | null,
      publicNonce: Uint8Array,
      key: Uint8Array,
    ): Uint8Array;
    crypto_aead_xchacha20poly1305_ietf_decrypt(
      secretNonce: Uint8Array | null,
      ciphertext: Uint8Array,
      additionalData: Uint8Array | null,
      publicNonce: Uint8Array,
      key: Uint8Array,
    ): Uint8Array;
    crypto_sign_seed_keypair(seed: Uint8Array): SodiumKeyPair;
    crypto_sign_detached(message: Uint8Array, privateKey: Uint8Array): Uint8Array;
    crypto_sign_verify_detached(signature: Uint8Array, message: Uint8Array, publicKey: Uint8Array): boolean;
    crypto_scalarmult(privateKey: Uint8Array, publicKey: Uint8Array): Uint8Array;
    crypto_scalarmult_base(privateKey: Uint8Array): Uint8Array;
    to_base64(data: Uint8Array, variant?: number): string;
    from_base64(data: string, variant?: number): Uint8Array;
    base64_variants: { ORIGINAL: number; URLSAFE_NO_PADDING: number };
  }
  const sodium: SodiumApi;
  export default sodium;
}
