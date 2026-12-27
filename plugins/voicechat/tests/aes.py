"""AES-128-GCM from the system's OpenSSL, so the tests don't check the plugin's crypto with itself."""

import ctypes
import ctypes.util
import os

lib = ctypes.CDLL(ctypes.util.find_library("crypto"))
for name in ("EVP_CIPHER_CTX_new", "EVP_aes_128_gcm"):
    getattr(lib, name).restype = ctypes.c_void_p
CIPHER = ctypes.c_void_p(lib.EVP_aes_128_gcm())
GET_TAG, SET_TAG = 16, 17


def _run(key, iv, data, tag=None):
    context = ctypes.c_void_p(lib.EVP_CIPHER_CTX_new())
    out, length = ctypes.create_string_buffer(len(data) + 16), ctypes.c_int()
    start, update, final = (lib.EVP_EncryptInit_ex, lib.EVP_EncryptUpdate, lib.EVP_EncryptFinal_ex) if tag is None else (lib.EVP_DecryptInit_ex, lib.EVP_DecryptUpdate, lib.EVP_DecryptFinal_ex)
    try:
        assert start(context, CIPHER, None, key, iv) == 1
        assert update(context, out, ctypes.byref(length), data, len(data)) == 1
        if tag is not None:
            lib.EVP_CIPHER_CTX_ctrl(context, SET_TAG, 16, tag)
        if final(context, ctypes.create_string_buffer(16), ctypes.byref(length)) != 1:
            raise ValueError("the tag is wrong")
        if tag is not None:
            return out.raw[:len(data)]
        made = ctypes.create_string_buffer(16)
        lib.EVP_CIPHER_CTX_ctrl(context, GET_TAG, 16, made)
        return out.raw[:len(data)] + made.raw
    finally:
        lib.EVP_CIPHER_CTX_free(context)


def seal(key, text):
    iv = os.urandom(12)
    return iv + _run(key, iv, text)


def unseal(key, sealed):
    return _run(key, sealed[:12], sealed[12:-16], sealed[-16:])
