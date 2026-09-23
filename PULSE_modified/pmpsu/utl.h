#pragma once

#define okvsHashFunctions  3
#define okvsLengthScale  1.27

using namespace osuCrypto;
#include <cryptoTools/Common/CLP.h>
#include <iostream>
#include <bitset>

inline void print_block(std::vector<osuCrypto::block> a) {

	for (u64 i = 0; i < a.size(); i++) {
		std::cout << a[i] << std::endl;
	}


}

inline void print_u8vec(std::vector<u8> a) {

	for (u64 i = 0; i < a.size(); i++) {
		std::cout << std::hex<< unsigned(a[i]);
	}

	std::cout << std::endl;

}

inline u64 get_hash(osuCrypto::block& element, u8& hashIdx, u64& num_bins)
        {	
			assert(&element != nullptr);
            u8* ptr = (u8*)&element;
            ptr += 2 * hashIdx;

            u64 h = *(u64*)ptr;
            return h % num_bins;
        }


inline void getExpParams(u64 setSize, u64& numSeeds, u64& numChosen)
	{

		if (setSize <= (1 << 8))
		{
			numSeeds = 1<<7;
			numChosen = 23;
		}
		else if (setSize <= (1 << 10))
		{
			numSeeds = 1<<7;
			numChosen = 24;
		}
		else if (setSize <= (1 << 12))
		{
			numSeeds = 1<<7;
			numChosen = 25;
		}
		else if (setSize <= (1 << 14))
		{
			numSeeds = 1<<8;
			numChosen = 20;
		}
		else if (setSize <= (1 << 16))
		{
			numSeeds = 1<<9;
			numChosen = 17;
		}
		else if (setSize <= (1 << 18))
		{
			numSeeds = 1<<10;
			numChosen = 15;
		}
		else if (setSize <= (1 << 20))
		{
			numSeeds = 1<<13;
			numChosen = 11;
		}
		else if (setSize <= (1 << 22))
		{
			numSeeds = 1<<14;
			numChosen = 11;
		}
		else if (setSize <= (1 << 24))
		{
			numSeeds = 1<<15;
			numChosen = 10;
		}
	}

// void permute(std::vector<u32> &pi, std::vector<block> &data){
//     std::vector<block> res(data.size());
//     for (size_t i = 0; i < pi.size(); ++i){
//         res[i] = data[pi[i]];
//     }
//     data.assign(res.begin(), res.end());
// }

inline void getBestExpParams(u64 setSize, u64& numSeeds, u64& numChosen, u64& boundCoeff)
	{
		// Fig 8
		if (setSize <= (1 << 5))
		{
			numSeeds = 1<<5;
			numChosen = 19;
			boundCoeff = 1 << 4;

		}
		else if (setSize <= (1 << 10))
		{
			numSeeds = 1 << 7;
			numChosen = 24;
			boundCoeff = 1 << 1;
		}
		else if (setSize <= (1 << 12))
		{
			numSeeds = 1 << 7;
			numChosen = 25;
			boundCoeff = 1 << 1;
		}
		else if (setSize <= (1 << 14))
		{
			numSeeds = 1 << 8;
			numChosen = 20;
			boundCoeff = 1 << 1;
		}
		else if (setSize <= (1 << 16))
		{
			numSeeds = 1 << 9;
			numChosen = 17;
			boundCoeff = 1 << 1;
		}
		else if (setSize <= (1 << 18))
		{
			numSeeds = 1 << 10;
			numChosen = 15;
			boundCoeff = 1 << 1;
		}
		else if (setSize <= (1 << 20))
		{
			numSeeds = 1 << 13;
			numChosen = 11;
			boundCoeff = 1 << 1;
		}
		else if (setSize <= (1 << 22))
		{
			numSeeds = 1 << 14;
			numChosen = 11;
			boundCoeff = 1 << 1;
		}
		else if (setSize <= (1 << 24))
		{
			numSeeds = 1 << 15;
			numChosen = 10;
			boundCoeff = 1 << 1;
		}
	}
