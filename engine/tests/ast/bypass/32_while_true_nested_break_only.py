# EXPECT: INFINITE_LOOP
def run():
    while True:
        for i in range(3):
            break
